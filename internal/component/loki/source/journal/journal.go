//go:build linux && cgo && promtail_journal_enabled

package journal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/loki/source/internal/positions"
	"github.com/grafana/alloy/internal/component/loki/source/journal/internal/sdjournal"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/lokipipelinev2"
)

func init() {
	component.Register(component.Registration{
		Name:      "loki.source.journal",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

var _ component.Component = (*Component)(nil)

// Component represents reading from a journal
type Component struct {
	opts           component.Options
	metrics        *metrics
	positions      positions.Positions
	targetsUpdated chan struct{}

	pipelineV2 bool
	fanout     *loki.Fanout
	fanoutV2   *loki.FanoutV2

	mut       sync.RWMutex
	tailer    *tailer
	args      Arguments
	healthErr error
}

// New creates a new  component.
func New(o component.Options, args Arguments) (*Component, error) {
	svc, err := o.GetServiceData(lokipipelinev2.ServiceName)
	if err != nil {
		return nil, err
	}

	err = os.MkdirAll(o.DataPath, 0750)
	if err != nil {
		return nil, err
	}

	positionPath := filepath.Join(o.DataPath, "positions.yml")
	if args.LegacyPosition != nil {
		if err := positions.ConvertLegacyPositionsFileJournal(args.LegacyPosition.File, args.LegacyPosition.Name, positionPath, o.ID, o.Logger); err != nil {
			return nil, err
		}
	}

	positionsFile, err := positions.New(o.Logger, positions.Config{
		Path: positionPath,
	})
	if err != nil {
		return nil, err
	}

	c := &Component{
		metrics:        newMetrics(o.Registerer),
		opts:           o,
		positions:      positionsFile,
		pipelineV2:     svc.(lokipipelinev2.Data).PipelineV2Enabled(),
		targetsUpdated: make(chan struct{}, 1),
		args:           args,
	}

	if c.pipelineV2 {
		c.fanoutV2 = loki.NewFanoutV2(args.ForwardTo)
	} else {
		c.fanout = loki.NewFanout(args.ForwardTo)
	}
	err = c.Update(args)
	return c, err
}

// Run starts the component.
func (c *Component) Run(ctx context.Context) error {
	defer func() {
		c.opts.Logger.Info("loki.source.journal component shutting down")
		c.mut.Lock()
		defer c.mut.Unlock()

		if c.tailer != nil {
			c.tailer.Stop()
		}
		c.positions.Stop()
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.targetsUpdated:
			c.reloadTailer()
		}
	}
}

// Update updates the fields of the component.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)
	c.mut.Lock()
	defer c.mut.Unlock()

	if c.pipelineV2 {
		c.fanoutV2.UpdateChildren(newArgs.ForwardTo)
	} else {
		c.fanout.UpdateChildren(newArgs.ForwardTo)
	}

	c.args = newArgs
	select {
	case c.targetsUpdated <- struct{}{}:
	default: // Update notification already sent
	}
	return nil
}

// CurrentHealth implements component.HealthComponent. It returns an unhealthy
// status if the server has terminated.
func (c *Component) CurrentHealth() component.Health {
	c.mut.RLock()
	defer c.mut.RUnlock()
	if c.healthErr == nil {
		return component.Health{
			Health:     component.HealthTypeHealthy,
			Message:    "journal tailer is running",
			UpdateTime: time.Now(),
		}
	}
	return component.Health{
		Health:     component.HealthTypeUnhealthy,
		Message:    c.healthErr.Error(),
		UpdateTime: time.Now(),
	}
}

func (c *Component) reloadTailer() {
	c.mut.RLock()
	tailer := c.tailer
	c.mut.RUnlock()

	if tailer != nil {
		tailer.Stop()
	}

	c.mut.Lock()
	defer c.mut.Unlock()

	tailer, err := newTailer(
		c.args.Path,
		c.args.Matches,
		c.args.MaxAge,
		tailerOptions{
			logger:  c.opts.Logger,
			metrics: c.metrics,
			batcher: c.newBatcher(),
			id:      c.opts.ID,
			pos:     c.positions,
			rcs:     alloy_relabel.ComponentToPromRelabelConfigs(c.args.RelabelRules),
			labels:  c.args.Labels,
			asJSON:  c.args.FormatAsJson,
		})

	if err != nil {
		c.tailer = nil
		c.opts.Logger.Error("error creating journal tailer", "err", err, "path", c.args.Path)
		c.healthErr = fmt.Errorf("error creating journal tailer: %w", err)
	} else {
		c.tailer = tailer
		c.tailer.Start()
		c.healthErr = nil
	}
}

func (c *Component) newBatcher() loki.Batcher {
	if c.pipelineV2 {
		// FIXME(kalleep): This should be configurable https://github.com/grafana/alloy/issues/7630
		const maxBatchSize = 100
		return loki.NewBatcherV2(c.opts.Logger, c.fanoutV2, maxBatchSize)
	}
	return loki.NewBatcherV1(c.fanout)
}

func newTailer(path, matches string, maxAge time.Duration, opts tailerOptions) (*tailer, error) {
	key := positions.CursorKey(opts.id)
	cursor := opts.pos.GetString(key, "")

	journal, err := sdjournal.New(sdjournal.Options{
		Path:    path,
		Cursor:  cursor,
		MaxAge:  maxAge,
		Matches: strings.Fields(matches),
	})
	if err != nil {
		return nil, err
	}

	return newTailerWithJournal(opts, journal), nil
}
