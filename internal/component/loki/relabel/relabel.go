package relabel

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/syntax"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/relabel"
)

func init() {
	component.Register(component.Registration{
		Name:      "loki.relabel",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   Exports{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

var (
	_ syntax.Defaulter = (*Arguments)(nil)
	_ syntax.Validator = (*Arguments)(nil)
)

// Arguments holds values which are used to configure the loki.relabel
// component.
type Arguments struct {
	// Where the relabeled metrics should be forwarded to.
	ForwardTo []loki.LogsReceiver `alloy:"forward_to,attr"`

	// The relabelling rules to apply to each log entry before it's forwarded.
	RelabelConfigs []*alloy_relabel.Config `alloy:"rule,block,optional"`

	// The maximum number of items to hold in the component's LRU cache.
	MaxCacheSize int `alloy:"max_cache_size,attr,optional"`
}

// SetToDefault implements syntax.Defaulter.
func (a *Arguments) SetToDefault() {
	*a = Arguments{
		MaxCacheSize: 10_000,
	}
}

// Validate implements syntax.Validator.
func (a *Arguments) Validate() error {
	if a.MaxCacheSize <= 0 {
		return errors.New("max_cache_size must be greater than 0")
	}
	return nil
}

// Exports holds values which are exported by the loki.relabel component.
type Exports struct {
	Receiver loki.LogsReceiver   `alloy:"receiver,attr"`
	Rules    alloy_relabel.Rules `alloy:"rules,attr"`
}

var (
	_ component.Component     = (*Component)(nil)
	_ component.LiveDebugging = (*Component)(nil)
)

// Component implements the loki.relabel component.
type Component struct {
	opts    component.Options
	metrics *metrics
	cache   *lru.Cache[model.Fingerprint, []cacheItem]

	receiver    loki.LogsReceiver
	fanout      *loki.Fanout
	interceptor *loki.InterceptorConsumer

	mut          sync.RWMutex
	stopped      bool
	rcs          []*relabel.Config
	maxCacheSize int

	debugDataPublisher livedebugging.DebugDataPublisher
}

// New creates a new loki.relabel component.
func New(o component.Options, args Arguments) (*Component, error) {
	cache, err := lru.New[model.Fingerprint, []cacheItem](args.MaxCacheSize)
	if err != nil {
		return nil, err
	}

	debugDataPublisher, err := o.GetServiceData(livedebugging.ServiceName)
	if err != nil {
		return nil, err
	}

	c := &Component{
		opts:               o,
		metrics:            newMetrics(o.Registerer),
		cache:              cache,
		maxCacheSize:       args.MaxCacheSize,
		debugDataPublisher: debugDataPublisher.(livedebugging.DebugDataPublisher),
		fanout:             loki.NewFanout(args.ForwardTo),
		receiver:           loki.NewLogsReceiver(loki.WithComponentID(o.ID)),
	}

	c.interceptor = loki.NewInterceptorConsumer(
		o.ID,
		// FIXME(kalleep): Forward entries through consumer interface once we have migrated at pipeline level.
		// See https://github.com/grafana/alloy/issues/4953
		loki.NewNopConsumer(),
		func(ctx context.Context, batch loki.Batch) (loki.Batch, error) {
			c.mut.RLock()
			defer c.mut.RUnlock()

			if c.stopped {
				return loki.Batch{}, loki.ErrConsumerStopped
			}

			c.metrics.entriesProcessed.Add(float64(batch.EntryLen()))

			batch.FilterMapStreams(func(stream loki.Stream) (loki.Stream, bool) {
				relabeled, ok := c.relabel(stream.Labels)

				var count uint64
				if ok {
					count = uint64(len(stream.Entries))
				}

				c.debugDataPublisher.PublishIfActive(livedebugging.NewData(
					livedebugging.ComponentID(c.opts.ID),
					livedebugging.LokiLog,
					count,
					func() string {
						if !ok {
							return fmt.Sprintf("stream: %s => <dropped>", stream.Labels.String())
						}
						return fmt.Sprintf("stream: %s => %s", stream.Labels.String(), relabeled.String())
					},
				))

				stream.Labels = relabeled
				return stream, ok
			})

			c.metrics.entriesOutgoing.Add(float64(batch.EntryLen()))
			return batch, nil
		},
	)

	// Call to Update() to set the relabelling rules once at the start and export rules and receiver.
	if err := c.Update(args); err != nil {
		return nil, err
	}

	return c, nil
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	defer func() {
		c.mut.Lock()
		defer c.mut.Unlock()
		c.stopped = true
	}()

	loki.ConsumeAndProcess(ctx, c.receiver, c.fanout, func(entry loki.Entry) (loki.Entry, bool) {
		c.mut.RLock()
		defer c.mut.RUnlock()
		c.metrics.entriesProcessed.Inc()

		relabeled, ok := c.relabel(entry.Labels)
		count := uint64(1)
		if !ok {
			count = 0
		}
		c.debugDataPublisher.PublishIfActive(livedebugging.NewData(
			livedebugging.ComponentID(c.opts.ID),
			livedebugging.LokiLog,
			count,
			func() string {
				if !ok {
					return fmt.Sprintf("entry: %s, labels: %s => <dropped>", entry.Line, entry.Labels.String())
				}
				return fmt.Sprintf("entry: %s, labels: %s => %s", entry.Line, entry.Labels.String(), relabeled.String())
			},
		))

		if !ok {
			c.opts.Logger.Debug("dropping entry after relabeling", "labels", entry.Labels.String())
			return loki.Entry{}, false
		}

		c.metrics.entriesOutgoing.Inc()
		entry.Labels = relabeled
		return entry, true
	})
	return nil
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	c.mut.Lock()
	defer c.mut.Unlock()

	newArgs := args.(Arguments)
	newRCS := alloy_relabel.ComponentToPromRelabelConfigs(newArgs.RelabelConfigs)
	if relabelingChanged(c.rcs, newRCS) {
		c.opts.Logger.Debug("received new relabel configs, purging cache")
		c.cache.Purge()
		c.metrics.cacheSize.Set(0)
	}
	if newArgs.MaxCacheSize != c.maxCacheSize {
		c.maxCacheSize = newArgs.MaxCacheSize
		evicted := c.cache.Resize(c.maxCacheSize)
		if evicted > 0 {
			c.opts.Logger.Debug("resizing the cache led to evicting items", "len_items_evicted", evicted)
		}
	}
	c.rcs = newRCS
	c.fanout.UpdateChildren(newArgs.ForwardTo)
	c.opts.OnStateChange(Exports{Receiver: c.receiver, Rules: newArgs.RelabelConfigs})

	return nil
}

type cacheItem struct {
	original  model.LabelSet
	relabeled model.LabelSet
}

func (c *Component) relabel(lset model.LabelSet) (model.LabelSet, bool) {
	hash := lset.FastFingerprint()

	// Label sets can share a fingerprint, so each key holds every label set
	// seen with it.
	items, found := c.cache.Get(hash)
	if found {
		for _, ci := range items {
			if lset.Equal(ci.original) {
				c.metrics.cacheHits.Inc()
				return ci.relabeled, len(ci.relabeled) > 0
			}
		}
	}

	c.metrics.cacheMisses.Inc()

	br := labels.NewBuilder(labels.EmptyLabels())
	for k, v := range lset {
		br.Set(string(k), string(v))
	}

	var relabeled model.LabelSet
	if relabel.ProcessBuilder(br, c.rcs...) {
		relabeled = make(model.LabelSet, len(lset))
		br.Range(func(lbl labels.Label) {
			relabeled[model.LabelName(lbl.Name)] = model.LabelValue(lbl.Value)
		})
	}

	c.cache.Add(hash, append(items, cacheItem{original: lset, relabeled: relabeled}))
	c.metrics.cacheSize.Set(float64(c.cache.Len()))

	return relabeled, len(relabeled) > 0
}

func (c *Component) LiveDebugging() {}

func relabelingChanged(prev, next []*relabel.Config) bool {
	if len(prev) != len(next) {
		return true
	}
	for i := range prev {
		if !reflect.DeepEqual(prev[i], next[i]) {
			return true
		}
	}
	return false
}
