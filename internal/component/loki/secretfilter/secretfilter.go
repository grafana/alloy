package secretfilter

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"github.com/spf13/viper"
	"github.com/zricethezav/gitleaks/v8/config"
	"github.com/zricethezav/gitleaks/v8/detect"
	"github.com/zricethezav/gitleaks/v8/report"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/sampling"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/service/lokipipelinev2"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
)

func init() {
	component.Register(component.Registration{
		Name:      "loki.secretfilter",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   Exports{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

// Arguments holds values which are used to configure the secretfilter component.
type Arguments struct {
	ForwardTo         []loki.LogsReceiver `alloy:"forward_to,attr"`
	OriginLabel       string              `alloy:"origin_label,attr,optional"`       // The label name to use for tracking metrics by origin (if empty, no origin metrics are collected)
	RedactWith        string              `alloy:"redact_with,attr,optional"`        // Template for redaction placeholder; $SECRET_NAME and $SECRET_HASH are replaced. When set, percentage-based redaction is not used.
	RedactPercent     uint                `alloy:"redact_percent,attr,optional"`     // When redact_with is not set: percent of the secret to redact (1-100; gitleaks-style: show leading (100-N)% + "...", 100 = "REDACTED"). 0 or unset defaults to 80.
	GitleaksConfig    string              `alloy:"gitleaks_config,attr,optional"`    // Path to a gitleaks TOML config file; if empty, the default gitleaks config is used
	Rate              float64             `alloy:"rate,attr,optional"`               // Sampling rate in [0.0, 1.0]: fraction of entries to process through the secret filter; rest are forwarded unchanged. 1.0 = process all (default).
	ProcessingTimeout time.Duration       `alloy:"processing_timeout,attr,optional"` // Maximum time allowed to process a single log entry. 0 (default) disables the timeout.
	DropOnTimeout     bool                `alloy:"drop_on_timeout,attr,optional"`    // When true, entries that exceed processing_timeout are dropped instead of forwarded unredacted. Requires processing_timeout to be set.
	LabelTimedOut     bool                `alloy:"label_timed_out,attr,optional"`    // When true, adds the label secretfilter="timed-out" to entries forwarded after a processing timeout. False (default) disables the label.
}

// Exports holds the values exported by the loki.secretfilter component.
type Exports struct {
	Receiver loki.LogsReceiver `alloy:"receiver,attr"`
}

// defaultRate is the default sampling rate (1.0 = process all entries).
const defaultRate = 1.0

// defaultRedactPercent is the percentage used for gitleaks-style redaction when redact_with is not set and redact_percent is 0 or out of range.
const defaultRedactPercent uint = 80

// DefaultArguments defines the default settings for log scraping.
var DefaultArguments = Arguments{
	Rate:          defaultRate,
	RedactPercent: defaultRedactPercent,
}

// SetToDefault implements syntax.Defaulter.
func (args *Arguments) SetToDefault() {
	*args = DefaultArguments
}

// Validate implements syntax.Validator.
func (args *Arguments) Validate() error {
	if err := sampling.ValidateRate(args.Rate); err != nil {
		return fmt.Errorf("secretfilter: %w", err)
	}
	return nil
}

var _ syntax.Validator = (*Arguments)(nil)

var (
	_ component.Component     = (*Component)(nil)
	_ component.LiveDebugging = (*Component)(nil)
	_ loki.Consumer           = (*Component)(nil)
)

// Component implements the loki.secretfilter component.
type Component struct {
	opts       component.Options
	log        *slog.Logger
	pipelineV2 bool

	receiver loki.LogsReceiver
	fanout   *loki.Fanout
	fanoutV2 *loki.FanoutV2

	mut      sync.RWMutex
	stopped  bool
	args     Arguments
	detector secretDetector

	// redactPercent is the effective percentage (1-100) for gitleaks-style redaction when redact_with is not set. Set at build/update.
	redactPercent uint

	// sampling state (used when 0 < Rate < 1)
	sampler *sampling.Sampler

	metrics            *metrics
	debugDataPublisher livedebugging.DebugDataPublisher
}

//nolint:staticcheck // DetectContext still requires detect.Fragment in gitleaks v8
type secretDetector interface {
	DetectContext(ctx context.Context, fragment detect.Fragment) []report.Finding
}

// Metrics exposed by this component:
//
//   - loki_secretfilter_secrets_redacted_total: Total number of secrets that have been redacted.
//   - loki_secretfilter_secrets_redacted_by_category_total: Number of secrets redacted, partitioned by rule name and origin label value.
//   - loki_secretfilter_processing_duration_seconds: Summary of time taken to process and redact log entries.
//   - loki_secretfilter_entries_bypassed_total: Total number of entries forwarded without processing due to sampling.
//   - loki_secretfilter_lines_timed_out_total: Total number of log lines that exceeded the processing timeout (regardless of whether they were dropped or forwarded).
//   - loki_secretfilter_lines_dropped_total: Total number of log lines dropped due to processing timeout (subset of lines_timed_out_total, only when drop_on_timeout is true).

type metrics struct {
	// Total number of secrets redacted
	secretsRedactedTotal prometheus.Counter

	// Number of secrets redacted by rule and origin (combined)
	secretsRedactedByCategory *prometheus.CounterVec

	// Summary of time taken for redaction log processing
	processingDuration prometheus.Summary

	// Total number of entries bypassed by sampling (forwarded unchanged)
	entriesBypassedTotal prometheus.Counter

	// Total number of log lines that exceeded the processing timeout, regardless of whether they were dropped or forwarded unredacted
	linesTimedOutTotal prometheus.Counter

	// Total number of log lines dropped due to processing timeout
	linesDroppedTotal prometheus.Counter
}

// newMetrics creates a new set of metrics for the secretfilter component.
func newMetrics(reg prometheus.Registerer) *metrics {
	var m metrics

	m.secretsRedactedTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Subsystem: "loki_secretfilter",
		Name:      "secrets_redacted_total",
		Help:      "Total number of secrets that have been redacted.",
	})

	m.secretsRedactedByCategory = prometheus.NewCounterVec(prometheus.CounterOpts{
		Subsystem: "loki_secretfilter",
		Name:      "secrets_redacted_by_category_total",
		Help:      "Number of secrets redacted, partitioned by rule name and origin label value.",
	}, []string{"rule", "origin"})

	m.processingDuration = prometheus.NewSummary(prometheus.SummaryOpts{
		Subsystem: "loki_secretfilter",
		Name:      "processing_duration_seconds",
		Help:      "Summary of the time taken to process and redact logs in seconds.",
		Objectives: map[float64]float64{
			0.5:  0.05,
			0.9:  0.01,
			0.99: 0.001,
		},
	})

	m.entriesBypassedTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Subsystem: "loki_secretfilter",
		Name:      "entries_bypassed_total",
		Help:      "Total number of entries forwarded without processing due to sampling.",
	})
	m.linesTimedOutTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Subsystem: "loki_secretfilter",
		Name:      "lines_timed_out_total",
		Help:      "Total number of log lines that exceeded the processing timeout, regardless of whether they were dropped or forwarded unredacted.",
	})

	m.linesDroppedTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Subsystem: "loki_secretfilter",
		Name:      "lines_dropped_total",
		Help:      "Total number of log lines dropped due to processing timeout.",
	})

	if reg != nil {
		m.secretsRedactedTotal = util.MustRegisterOrGet(reg, m.secretsRedactedTotal).(prometheus.Counter)
		m.secretsRedactedByCategory = util.MustRegisterOrGet(reg, m.secretsRedactedByCategory).(*prometheus.CounterVec)
		m.processingDuration = util.MustRegisterOrGet(reg, m.processingDuration).(prometheus.Summary)
		m.entriesBypassedTotal = util.MustRegisterOrGet(reg, m.entriesBypassedTotal).(prometheus.Counter)
		m.linesTimedOutTotal = util.MustRegisterOrGet(reg, m.linesTimedOutTotal).(prometheus.Counter)
		m.linesDroppedTotal = util.MustRegisterOrGet(reg, m.linesDroppedTotal).(prometheus.Counter)
	}

	return &m
}

// loadGitleaksConfig reads a gitleaks TOML config from path and returns a config.Config.
func loadGitleaksConfig(path string) (config.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return config.Config{}, fmt.Errorf("read gitleaks config: %w", err)
	}
	v := viper.New()
	v.SetConfigType("toml")
	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		return config.Config{}, fmt.Errorf("parse gitleaks config: %w", err)
	}
	var vc config.ViperConfig
	if err := v.Unmarshal(&vc); err != nil {
		return config.Config{}, fmt.Errorf("unmarshal gitleaks config: %w", err)
	}
	cfg, err := vc.Translate()
	if err != nil {
		return config.Config{}, fmt.Errorf("translate gitleaks config: %w", err)
	}
	cfg.Path = path
	return cfg, nil
}

// newDetectorFromArgs creates a gitleaks detector from component arguments.
// If GitleaksConfig is empty, the default gitleaks config is used.
func newDetectorFromArgs(args Arguments) (*detect.Detector, error) {
	if args.GitleaksConfig == "" {
		return detect.NewDetectorDefaultConfig()
	}
	cfg, err := loadGitleaksConfig(args.GitleaksConfig)
	if err != nil {
		return nil, err
	}
	return detect.NewDetector(cfg), nil
}

// New creates a new loki.secretfilter component.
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
		log:                o.Logger,
		pipelineV2:         svc.(lokipipelinev2.Data).PipelineV2Enabled(),
		metrics:            newMetrics(o.Registerer),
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
	defer o.OnStateChange(Exports{Receiver: c.receiver})

	if err := c.Update(args); err != nil {
		c.stopped = true
		return nil, err
	}

	c.log.Debug(
		"loki.secretfilter initialized",
		"origin_label", args.OriginLabel,
		"redact_with", args.RedactWith,
		"redact_percent", c.redactPercent,
		"gitleaks_config", args.GitleaksConfig,
		"rate", args.Rate,
		"processing_timeout", args.ProcessingTimeout,
		"drop_on_timeout", args.DropOnTimeout,
		"label_timed_out", args.LabelTimedOut,
	)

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

		newEntry, err := c.processor().processEntry(ctx, entry)
		if err != nil {
			return loki.Entry{}, false
		}

		c.debugDataPublisher.PublishIfActive(livedebugging.NewData(
			livedebugging.ComponentID(c.opts.ID),
			livedebugging.LokiLog,
			1,
			func() string {
				return fmt.Sprintf("%s => %s", entry.Line, newEntry.Line)
			},
		))
		return newEntry, true
	})

	return nil
}

// Consume implements loki.Consumer.
func (c *Component) Consume(ctx context.Context, batch loki.Batch) error {
	c.mut.RLock()
	stopped, p := c.stopped, c.processor()
	c.mut.RUnlock()

	if stopped {
		return fmt.Errorf("%s: %w", c.opts.ID, loki.ErrConsumerStopped)
	}

	var terminalErr error
	batch.FilterMap(func(entry loki.Entry) (loki.Entry, bool) {
		if terminalErr != nil {
			return entry, false
		}

		newEntry, err := p.processEntry(ctx, entry)
		if err != nil {
			if !errors.Is(err, errProcessingTimeout) {
				terminalErr = err
			}
			return entry, false
		}

		c.debugDataPublisher.PublishIfActive(livedebugging.NewData(
			livedebugging.ComponentID(c.opts.ID),
			livedebugging.LokiLog,
			1,
			func() string {
				return fmt.Sprintf("%s => %s", entry.Line, newEntry.Line)
			},
		))
		return newEntry, true
	})

	if terminalErr != nil {
		return terminalErr
	}

	if batch.EntryLen() == 0 {
		return nil
	}

	return c.fanoutV2.Consume(ctx, batch)
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)

	if c.pipelineV2 {
		c.fanoutV2.UpdateChildren(newArgs.ForwardTo)
	} else {
		c.fanout.UpdateChildren(newArgs.ForwardTo)
	}

	detector, err := newDetectorFromArgs(newArgs)
	if err != nil {
		return fmt.Errorf("failed to create gitleaks detector: %w", err)
	}

	c.mut.Lock()
	defer c.mut.Unlock()

	c.args = newArgs
	c.detector = detector
	if newArgs.RedactPercent >= 1 && newArgs.RedactPercent <= 100 {
		c.redactPercent = newArgs.RedactPercent
	} else {
		c.redactPercent = defaultRedactPercent
	}

	c.sampler = sampling.NewSampler(newArgs.Rate)

	c.log.Debug(
		"loki.secretfilter config updated",
		"origin_label", newArgs.OriginLabel,
		"redact_with", newArgs.RedactWith,
		"redact_percent", c.redactPercent,
		"gitleaks_config", newArgs.GitleaksConfig,
		"rate", newArgs.Rate,
		"processing_timeout", newArgs.ProcessingTimeout,
		"drop_on_timeout", newArgs.DropOnTimeout,
		"label_timed_out", newArgs.LabelTimedOut,
	)

	return nil
}

func (c *Component) LiveDebugging() {}

// processor must be called with c.mut held.
func (c *Component) processor() processor {
	return processor{
		log:           c.log,
		args:          c.args,
		detector:      c.detector,
		redactPercent: c.redactPercent,
		sampler:       c.sampler,
		metrics:       c.metrics,
	}
}

// processor holds the state needed to process entries, so Consume can process
// a batch without holding c.mut.
type processor struct {
	log           *slog.Logger
	args          Arguments
	detector      secretDetector
	redactPercent uint
	sampler       *sampling.Sampler
	metrics       *metrics
}

// shouldProcessEntry returns true if this entry should be processed through the secret filter (rate = probability of process).
func (c processor) shouldProcessEntry() bool {
	if c.sampler == nil {
		return true
	}
	return c.sampler.ShouldSample()
}

var errProcessingTimeout = errors.New("processing timeout exceeded")

// processEntry scans the log entry for secrets and redacts any it finds.
//
// A nil error means the returned entry should be forwarded. errProcessingTimeout
// means processing_timeout was exceeded with drop_on_timeout set and the entry
// should be dropped, without drop_on_timeout the entry is returned with any
// partial findings redacted. Any other error means the caller's context was
// cancelled and the entry was never fully scanned.
func (c processor) processEntry(ctx context.Context, entry loki.Entry) (loki.Entry, error) {
	if !c.shouldProcessEntry() {
		c.metrics.entriesBypassedTotal.Inc()
		c.log.Debug("entry bypassed by sampling", "rate", c.args.Rate)
		return entry, nil
	}

	start := time.Now()
	defer func() {
		c.metrics.processingDuration.Observe(time.Since(start).Seconds())
	}()

	if c.args.ProcessingTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, c.args.ProcessingTimeout, errProcessingTimeout)
		defer cancel()
	}

	//nolint:staticcheck // DetectContext still requires detect.Fragment in v8
	findings := c.detector.DetectContext(ctx, detect.Fragment{Raw: entry.Line})

	if err := context.Cause(ctx); err != nil {
		if !errors.Is(err, errProcessingTimeout) {
			return loki.Entry{}, err
		}

		c.metrics.linesTimedOutTotal.Inc()
		c.log.Debug("processing timeout exceeded", "drop_on_timeout", c.args.DropOnTimeout, "partial_findings", len(findings))
		if c.args.DropOnTimeout {
			c.log.Debug("entry dropped", "reason", "processing_timeout")
			c.metrics.linesDroppedTotal.Inc()
			return loki.Entry{}, err
		}

		if c.args.LabelTimedOut {
			entry = withLabel(entry, "secretfilter", "timed-out")
		}
	}

	if len(findings) == 0 {
		return entry, nil
	}
	c.log.Debug("secrets detected in line", "findings", len(findings))
	return c.redactLine(entry, findings), nil
}

// redactLine redacts each finding in the log line and records metrics.
func (c processor) redactLine(entry loki.Entry, findings []report.Finding) loki.Entry {
	line := entry.Line

	originValue := ""
	if c.args.OriginLabel != "" && len(entry.Labels) > 0 {
		if value, ok := entry.Labels[model.LabelName(c.args.OriginLabel)]; ok {
			originValue = string(value)
		}
	}

	for i := range findings {
		finding := &findings[i]
		ruleName := finding.RuleID
		originalSecret := finding.Secret

		var replacement string
		if c.args.RedactWith != "" {
			redactWith := c.args.RedactWith
			redactWith = strings.ReplaceAll(redactWith, "$SECRET_NAME", ruleName)
			redactWith = strings.ReplaceAll(redactWith, "$SECRET_HASH", hashSecret(originalSecret))
			replacement = redactWith
		} else {
			// Percentage-based redaction (default is 80%)
			finding.Redact(c.redactPercent)
			replacement = finding.Secret
		}

		line = strings.ReplaceAll(line, originalSecret, replacement)

		c.metrics.secretsRedactedTotal.Inc()
		c.metrics.secretsRedactedByCategory.WithLabelValues(ruleName, originValue).Inc()
	}
	entry.Line = line
	return entry
}

// hashSecret returns a short hex-encoded SHA-1 hash of the secret for use in redaction placeholders.
func hashSecret(secret string) string {
	sum := sha1.Sum([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// withLabel returns a copy of the entry with the given label set to value.
func withLabel(entry loki.Entry, name, value string) loki.Entry {
	newLabels := maps.Clone(entry.Labels)
	newLabels[model.LabelName(name)] = model.LabelValue(value)
	entry.Labels = newLabels
	return entry
}
