package file

import (
	"context"
	"encoding"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/grafana/dskit/backoff"
	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/component/loki/source"
	"github.com/grafana/alloy/internal/component/loki/source/internal/positions"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/lokipipelinev2"
)

func init() {
	component.Register(component.Registration{
		Name:      "loki.source.file",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

const (
	labelPath        = "__path__"
	labelPathExclude = "__path_exclude__"
	labelFilename    = "filename"
)

// Arguments holds values which are used to configure the loki.source.file
// component.
type Arguments struct {
	Config `alloy:",squash"`

	// ForwardTo is where the component sends log entries. It connects Alloy
	// components, so it isn't part of Config.
	ForwardTo []loki.LogsReceiver `alloy:"forward_to,attr"`
}

// RequiredFields implements syntax.RequiredFielder.
func (Arguments) RequiredFields() []string { return []string{"forward_to"} }

// Config holds the settings of loki.source.file. The OTel Engine decodes the
// same struct from Collector YAML.
type Config struct {
	Targets              []discovery.Target   `mapstructure:"targets"`
	Encoding             string               `mapstructure:"encoding"`
	DecompressionConfig  DecompressionConfig  `mapstructure:"decompression"`
	FileWatch            FileWatch            `mapstructure:"file_watch"`
	FileMatch            FileMatch            `mapstructure:"file_match"`
	TailFromEnd          bool                 `mapstructure:"tail_from_end"`
	LegacyPositionsFile  string               `mapstructure:"legacy_positions_file"`
	OnPositionsFileError OnPositionsFileError `mapstructure:"on_positions_file_error"`
}

// RequiredFields implements syntax.RequiredFielder.
func (Config) RequiredFields() []string { return []string{"targets"} }

type OnPositionsFileError string

const (
	OnPositionsFileErrorSkip             OnPositionsFileError = "skip"
	OnPositionsFileErrorRestartEnd       OnPositionsFileError = "restart_from_end"
	OnPositionsFileErrorRestartBeginning OnPositionsFileError = "restart_from_beginning"
)

func (o OnPositionsFileError) MarshalText() ([]byte, error) {
	return []byte(string(o)), nil
}

func (o *OnPositionsFileError) UnmarshalText(text []byte) error {
	s := OnPositionsFileError(text)
	switch s {
	case OnPositionsFileErrorSkip, OnPositionsFileErrorRestartEnd, OnPositionsFileErrorRestartBeginning:
		*o = s
	default:
		return fmt.Errorf("unknown OnPositionsFileError value: %s", s)
	}
	return nil
}

// SetToDefault implements syntax.Defaulter.
func (c *Config) SetToDefault() {
	c.FileWatch.SetToDefault()
	c.FileMatch.SetToDefault()
	c.OnPositionsFileError = OnPositionsFileErrorRestartBeginning
}

// Validate implements syntax.Validator.
func (c *Config) Validate() error {
	return errors.Join(c.FileMatch.Validate(), c.DecompressionConfig.Validate())
}

type FileWatch struct {
	MinPollFrequency time.Duration `mapstructure:"min_poll_frequency"`
	MaxPollFrequency time.Duration `mapstructure:"max_poll_frequency"`
}

func (a *FileWatch) SetToDefault() {
	*a = FileWatch{
		MinPollFrequency: 250 * time.Millisecond,
		MaxPollFrequency: 250 * time.Millisecond,
	}
}

type FileMatch struct {
	Enabled         bool          `mapstructure:"enabled"`
	SyncPeriod      time.Duration `mapstructure:"sync_period"`
	IgnoreOlderThan time.Duration `mapstructure:"ignore_older_than"`
}

func (a *FileMatch) SetToDefault() {
	*a = FileMatch{
		Enabled:    false,
		SyncPeriod: 10 * time.Second,
	}
}

func (a *FileMatch) Validate() error {
	if a.SyncPeriod <= 0 {
		return errors.New("sync period must be greater than 0")
	}
	return nil
}

type DecompressionConfig struct {
	Enabled      bool              `mapstructure:"enabled"`
	InitialDelay time.Duration     `mapstructure:"initial_delay"`
	Format       CompressionFormat `mapstructure:"format"`
}

// Validate checks that a format is set when decompression is enabled.
func (d *DecompressionConfig) Validate() error {
	if d.Enabled && d.Format == "" {
		return errors.New("decompression.format must be set when decompression is enabled")
	}
	return nil
}

func (d DecompressionConfig) GetFormat() string {
	if d.Enabled {
		return d.Format.String()
	}
	return ""
}

func supportedCompressedFormats() map[string]struct{} {
	return map[string]struct{}{
		"gz":  {},
		"z":   {},
		"bz2": {},
		// TODO: add support for zip.
	}
}

type CompressionFormat string

var (
	_ encoding.TextMarshaler   = CompressionFormat("")
	_ encoding.TextUnmarshaler = (*CompressionFormat)(nil)
)

func (ut CompressionFormat) String() string {
	return string(ut)
}

// MarshalText implements encoding.TextMarshaler.
func (ut CompressionFormat) MarshalText() (text []byte, err error) {
	return []byte(ut.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (ut *CompressionFormat) UnmarshalText(text []byte) error {
	s := string(text)
	_, ok := supportedCompressedFormats()[s]
	if !ok {
		return fmt.Errorf(
			"unsupported compression format: %q - please use one of %q",
			s,
			strings.Join(slices.Collect(maps.Keys(supportedCompressedFormats())), ", "),
		)
	}
	*ut = CompressionFormat(s)
	return nil
}

var _ component.Component = (*Component)(nil)

// Component implements the loki.source.file component.
type Component struct {
	opts component.Options

	metrics *metrics

	// mut is used to protect access to args, resolver and scheduler.
	mut sync.RWMutex
	// args stores the latest configuration used by the component.
	// Note: receivers are stored separately with their own lock to avoid
	// unnecessary contention with scheduling operations.
	args Arguments
	// resolver translates discovery targets into concrete file paths. It can
	// be swapped at runtime (e.g., static vs. globbing) when Update() applies
	// new arguments.
	resolver resolver
	// scheduler owns the lifecycle of sources.
	scheduler *source.Scheduler[positions.Entry]

	// watcher is a background trigger that periodically invokes
	// scheduling when file matching is enabled.
	watcher *time.Ticker

	handler loki.LogsReceiver
	posFile positions.Positions

	fanout *loki.Fanout

	pipelineV2 bool
	fanoutV2   *loki.FanoutV2
}

// New creates a new loki.source.file component.
func New(o component.Options, args Arguments) (*Component, error) {
	svc, err := o.GetServiceData(lokipipelinev2.ServiceName)
	if err != nil {
		return nil, err
	}

	err = os.MkdirAll(o.DataPath, 0750)
	if err != nil && !os.IsExist(err) {
		return nil, err
	}
	newPositionsPath := filepath.Join(o.DataPath, "positions.yml")
	// Check to see if we can convert the legacy positions file to the new format.
	if args.LegacyPositionsFile != "" {
		if err := positions.ConvertLegacyPositionsFile(args.LegacyPositionsFile, newPositionsPath, o.Logger); err != nil {
			return nil, err
		}
	}
	positionsFile, err := positions.New(o.Logger, positions.Config{
		Path: newPositionsPath,
	})
	if err != nil {
		return nil, err
	}

	c := &Component{
		opts:       o,
		metrics:    newMetrics(o.Registerer),
		pipelineV2: svc.(lokipipelinev2.Data).PipelineV2Enabled(),
		posFile:    positionsFile,
		scheduler:  source.NewScheduler[positions.Entry](),
		watcher:    time.NewTicker(args.FileMatch.SyncPeriod),
	}

	if c.pipelineV2 {
		c.fanoutV2 = loki.NewFanoutV2(args.ForwardTo)
	} else {
		c.fanout = loki.NewFanout(args.ForwardTo)
		c.handler = loki.NewLogsReceiver()
	}

	// Call to Update() to start sources and set receivers once at the start.
	if err := c.Update(args); err != nil {
		return nil, err
	}

	return c, nil
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	defer func() {
		c.opts.Logger.Info("loki.source.file component shutting down, stopping sources and positions file")
		c.mut.Lock()
		defer c.mut.Unlock()
		c.watcher.Stop()
		c.scheduler.Stop()
		c.posFile.Stop()
	}()

	var wg sync.WaitGroup

	if !c.pipelineV2 {
		// Start consume and fanout loop
		wg.Go(func() { loki.Consume(ctx, c.handler, c.fanout) })
	}

	wg.Go(func() {
		const prunePositionsPeriod = 10 * time.Second
		pruneTicker := time.NewTicker(prunePositionsPeriod)
		defer pruneTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-c.watcher.C:
				c.mut.Lock()
				if !c.args.FileMatch.Enabled {
					c.mut.Unlock()
					continue
				}
				c.scheduleSources()
				c.mut.Unlock()
			case <-pruneTicker.C:
				c.mut.Lock()
				c.prunePositions()
				c.mut.Unlock()
			}
		}
	})

	wg.Wait()
	return nil
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)

	// It's important to have the same lock order in Update and Run to avoid
	// deadlocks.
	c.mut.Lock()
	defer c.mut.Unlock()

	if c.pipelineV2 {
		c.fanoutV2.UpdateChildren(newArgs.ForwardTo)
	} else {
		c.fanout.UpdateChildren(newArgs.ForwardTo)
	}

	// Choose resolver on FileMatch.
	if newArgs.FileMatch.Enabled {
		c.resolver = newGlobResolver(c.opts.Logger, newArgs.FileMatch.IgnoreOlderThan)
	} else {
		c.resolver = newStaticResolver()
	}

	if newArgs.FileMatch.SyncPeriod != c.args.FileMatch.SyncPeriod {
		c.watcher.Reset(newArgs.FileMatch.SyncPeriod)
	}

	c.args = newArgs

	c.scheduleSources()
	return nil
}

// scheduleSources resolves desired targets and reconciles the scheduler to
// match the desired state.
// Caller must hold write lock on c.mut before calling this function.
func (c *Component) scheduleSources() {
	source.Reconcile(
		c.opts.Logger,
		c.scheduler,
		c.resolver.Resolve(c.args.Targets),
		func(target resolvedTarget) positions.Entry {
			return positions.Entry{Path: target.Path, Labels: target.Labels.String()}
		},
		func(_ positions.Entry, target resolvedTarget) (source.Source[positions.Entry], error) {
			fi, err := os.Stat(target.Path)
			if err != nil {
				c.metrics.totalBytes.DeleteLabelValues(target.Path)
				return nil, fmt.Errorf("failed to tail file, stat failed: %w", err)
			}

			if fi.IsDir() {
				c.metrics.totalBytes.DeleteLabelValues(target.Path)
				return nil, errors.New("failed to tail file, is directory")
			}

			c.metrics.totalBytes.WithLabelValues(target.Path).Set(float64(fi.Size()))

			return c.newSource(sourceOptions{
				path:                 target.Path,
				labels:               target.Labels,
				encoding:             c.args.Encoding,
				decompressionConfig:  c.args.DecompressionConfig,
				fileWatch:            c.args.FileWatch,
				tailFromEnd:          c.args.TailFromEnd,
				onPositionsFileError: c.args.OnPositionsFileError,
				legacyPositionUsed:   c.args.LegacyPositionsFile != "",
			})
		},
	)
}

// prunePositions removes positions for files that are not tailed and no longer
// exist. Positions are kept when existence can't be determined.
// Caller must hold write lock on c.mut before calling this function.
func (c *Component) prunePositions() {
	c.posFile.RemoveIf(func(e positions.Entry) bool {
		if c.scheduler.Contains(e) {
			return false
		}
		_, err := os.Stat(e.Path)
		return os.IsNotExist(err)
	})
}

type debugInfo struct {
	TargetsInfo []sourceDebugInfo `alloy:"targets_info,block"`
}

type sourceDebugInfo struct {
	Path       string `alloy:"path,attr"`
	Labels     string `alloy:"labels,attr"`
	IsRunning  bool   `alloy:"is_running,attr"`
	ReadOffset int64  `alloy:"read_offset,attr"`
}

// DebugInfo returns information about the status of tailed targets.
// TODO(@tpaschalis) Decorate with more debug information once it's made
// available, such as the last time a log line was read.
func (c *Component) DebugInfo() any {
	c.mut.RLock()
	defer c.mut.RUnlock()
	var res debugInfo
	for s := range c.scheduler.Sources() {
		ds, ok := s.(source.DebugSource)
		if ok {
			res.TargetsInfo = append(res.TargetsInfo, ds.DebugInfo().(sourceDebugInfo))
		}
	}
	return res
}

type sourceOptions struct {
	path                 string
	labels               model.LabelSet
	encoding             string
	decompressionConfig  DecompressionConfig
	fileWatch            FileWatch
	tailFromEnd          bool
	onPositionsFileError OnPositionsFileError
	legacyPositionUsed   bool
}

// newSource will return a decompressor source if enabled, otherwise a tailer source.
func (c *Component) newSource(opts sourceOptions) (source.Source[positions.Entry], error) {
	tailer := newTailer(
		c.metrics,
		c.opts.Logger,
		c.newBatcher,
		c.posFile,
		opts,
	)

	// When decompression is enabled we don't retry starting tailer.
	if opts.decompressionConfig.Enabled {
		return tailer, nil
	}

	return source.NewSourceWithRetry(tailer, backoff.Config{
		MinBackoff: 1 * time.Second,
		MaxBackoff: 10 * time.Second,
	}), nil
}

func (c *Component) newBatcher(labels model.LabelSet) loki.StreamBatcher {
	if c.pipelineV2 {
		// FIXME(kalleep): This should be configurable https://github.com/grafana/alloy/issues/7630
		const maxBatchSize = 100
		return loki.NewStreamBatcherV2(c.opts.Logger, c.fanoutV2, labels, maxBatchSize)
	}
	return loki.NewStreamBatcherV1(c.handler, labels)
}
