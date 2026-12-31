package relabel

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/service/lokipipelinev2"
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
	_ loki.Consumer           = (*Component)(nil)
)

// Component implements the loki.relabel component.
type Component struct {
	opts       component.Options
	pipelineV2 bool
	metrics    *metrics
	cache      *lru.Cache[model.Fingerprint, []cacheItem]

	receiver loki.LogsReceiver
	fanout   *loki.Fanout
	fanoutV2 *loki.FanoutV2

	mut          sync.RWMutex
	stopped      bool
	rcs          []*relabel.Config
	maxCacheSize int

	debugDataPublisher livedebugging.DebugDataPublisher
}

// New creates a new loki.relabel component.
func New(o component.Options, args Arguments) (*Component, error) {
	debugDataPublisher, err := o.GetServiceData(livedebugging.ServiceName)
	if err != nil {
		return nil, err
	}

	svc, err := o.GetServiceData(lokipipelinev2.ServiceName)
	if err != nil {
		return nil, err
	}

	c := &Component{
		opts:               o,
		pipelineV2:         svc.(lokipipelinev2.Data).PipelineV2Enabled(),
		metrics:            newMetrics(o.Registerer),
		maxCacheSize:       args.MaxCacheSize,
		debugDataPublisher: debugDataPublisher.(livedebugging.DebugDataPublisher),
	}

	if c.pipelineV2 {
		c.fanoutV2 = loki.NewFanoutV2(args.ForwardTo)
		c.receiver = loki.NewLogsReceiverV2(c, o.ID)
	} else {
		c.fanout = loki.NewFanout(args.ForwardTo)
		c.receiver = loki.NewLogsReceiver(loki.WithComponentID(o.ID))
	}

	// Export when New returns, also on failure. A failed New exports a stopped
	// receiver, so dependents retry until the component is rebuilt.
	defer o.OnStateChange(Exports{Receiver: c.receiver, Rules: args.RelabelConfigs})

	// Call to Update() to set the relabelling rules once at the start.
	if err := c.Update(args); err != nil {
		c.stopped = true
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

	if c.pipelineV2 {
		<-ctx.Done()
		return nil
	}

	loki.ConsumeAndProcess(ctx, c.receiver, c.fanout, func(entry loki.Entry) (loki.Entry, bool) {
		c.mut.RLock()
		defer c.mut.RUnlock()
		c.metrics.entriesProcessed.Inc()

		relabeled, ok := c.relabeler().relabel(entry.Labels)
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
	newArgs := args.(Arguments)

	if c.pipelineV2 {
		c.fanoutV2.UpdateChildren(newArgs.ForwardTo)
	} else {
		c.fanout.UpdateChildren(newArgs.ForwardTo)
	}

	c.mut.Lock()
	defer c.mut.Unlock()

	newRCS := alloy_relabel.ComponentToPromRelabelConfigs(newArgs.RelabelConfigs)
	if relabelingChanged(c.rcs, newRCS) || c.cache == nil {
		c.opts.Logger.Debug("received new relabel configs, replacing cache")

		// A new cache, so a Consume still relabeling with the old rules adds its
		// result to a cache that is no longer read.
		cache, err := lru.New[model.Fingerprint, []cacheItem](newArgs.MaxCacheSize)

		// lru.New only fails for a size <= 0, which Validate rejects.
		if err != nil {
			return err
		}

		c.cache = cache
		c.maxCacheSize = newArgs.MaxCacheSize
		c.metrics.cacheSize.Set(0)
	} else if newArgs.MaxCacheSize != c.maxCacheSize {
		c.maxCacheSize = newArgs.MaxCacheSize
		evicted := c.cache.Resize(c.maxCacheSize)
		if evicted > 0 {
			c.opts.Logger.Debug("resizing the cache led to evicting items", "len_items_evicted", evicted)
		}
	}

	c.rcs = newRCS
	c.opts.OnStateChange(Exports{Receiver: c.receiver, Rules: newArgs.RelabelConfigs})

	return nil
}

// Consume implements loki.Consumer.
func (c *Component) Consume(ctx context.Context, batch loki.Batch) error {
	c.mut.RLock()
	stopped, r := c.stopped, c.relabeler()
	c.mut.RUnlock()

	if stopped {
		return fmt.Errorf("%s: %w", c.opts.ID, loki.ErrConsumerStopped)
	}

	c.metrics.entriesProcessed.Add(float64(batch.EntryLen()))

	batch.FilterMapStreams(func(stream loki.Stream) (loki.Stream, bool) {
		relabeled, ok := r.relabel(stream.Labels)

		if c.debugDataPublisher.IsActive(livedebugging.ComponentID(c.opts.ID)) {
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
		}

		if !ok {
			c.opts.Logger.Debug("dropping stream after relabeling", "labels", stream.Labels.String())
			return stream, false
		}

		stream.Labels = relabeled
		return stream, true
	})

	if batch.EntryLen() == 0 {
		return nil
	}

	c.metrics.entriesOutgoing.Add(float64(batch.EntryLen()))
	return c.fanoutV2.Consume(ctx, batch)
}

func (c *Component) LiveDebugging() {}

// relabeler must be called with c.mut held.
func (c *Component) relabeler() relabeler {
	return relabeler{
		cache:   c.cache,
		rcs:     c.rcs,
		metrics: c.metrics,
	}
}

// relabeler holds the state needed to relabel label sets, so Consume can
// relabel a batch without holding c.mut.
type relabeler struct {
	cache   *lru.Cache[model.Fingerprint, []cacheItem]
	rcs     []*relabel.Config
	metrics *metrics
}

type cacheItem struct {
	original  model.LabelSet
	relabeled model.LabelSet
}

func (r relabeler) relabel(lset model.LabelSet) (model.LabelSet, bool) {
	hash := lset.FastFingerprint()

	// Label sets can share a fingerprint, so each key holds every label set
	// seen with it.
	items, found := r.cache.Get(hash)
	if found {
		for _, ci := range items {
			if lset.Equal(ci.original) {
				r.metrics.cacheHits.Inc()
				return ci.relabeled, len(ci.relabeled) > 0
			}
		}
	}

	r.metrics.cacheMisses.Inc()

	br := labels.NewBuilder(labels.EmptyLabels())
	for k, v := range lset {
		br.Set(string(k), string(v))
	}

	var relabeled model.LabelSet
	if relabel.ProcessBuilder(br, r.rcs...) {
		relabeled = make(model.LabelSet, len(lset))
		br.Range(func(lbl labels.Label) {
			relabeled[model.LabelName(lbl.Name)] = model.LabelValue(lbl.Value)
		})
	}

	// Clip so append copies: a cached slice is read by concurrent callers and
	// must never be written.
	r.cache.Add(hash, append(slices.Clip(items), cacheItem{original: lset, relabeled: relabeled}))
	r.metrics.cacheSize.Set(float64(r.cache.Len()))

	return relabeled, len(relabeled) > 0
}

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
