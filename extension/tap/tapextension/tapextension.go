// Package tapextension implements the tap extension.
//
// Listing it in service.extensions turns capture on: the converter then adds a
// tap processor to every traces pipeline. The tap does nothing until a session
// file starts a session. The extension watches that one file, so a session
// starts and ends, and its processors change, with no reload of the collector.
// Missing or empty means no session.
//
// The tap sends only to the destinations defined in the extension's settings,
// which are part of the collector's configuration. The session file names one
// of them, so whoever can write that file can start and stop a session and
// choose what it records, but can't make the tap send somewhere else.
package tapextension

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/extension"
	"go.uber.org/zap"

	"github.com/grafana/alloy/extension/tap/internal/tap"
)

// DefaultReloadInterval is how often the files are read.
const DefaultReloadInterval = 10 * time.Second

// Type is the type of the extension.
var Type = component.MustNewType("tap")

// Config is the configuration of the tap extension.
type Config struct {
	// Session is the path of the session file: YAML with a list of `sessions`,
	// each with the `destination` to send a copy of the traces to, by name, and
	// optionally `processors`, the settings of the collector processors to apply
	// to the copy, by name (`filter`, `probabilistic_sampler`). Missing or empty
	// means there is no session, and the tap is off. For now there is one session.
	Session string `mapstructure:"session"`
	// Destinations are the places a session may send to, by name. They are in
	// the collector's configuration, not in the session file, on purpose. A
	// destination is either:
	//   - push: the settings of an OTLP/HTTP client, as the otlphttp exporter
	//     takes them: `endpoint`, `tls`, `auth`, `headers`, `timeout`...
	//   - pull: `listen`, the settings of a gRPC server, such as `endpoint`
	//     (localhost:4320 by default), `tls` and `auth`. Clients connect to it, say
	//     what they want to record, and receive the copy on the same stream.
	Destinations map[string]map[string]any `mapstructure:"destinations"`
	// ReloadInterval is how often the file is read.
	ReloadInterval time.Duration `mapstructure:"reload_interval"`
	// QueueDirectory, when set, makes the queue of the traces a session hasn't
	// sent persistent, in this directory, with the stock file_storage
	// extension. A restart of the collector during a session then loses
	// nothing. The queue is deleted when the session ends. Needs a writable
	// directory.
	QueueDirectory string `mapstructure:"queue_directory"`
}

// Validate implements component.ConfigValidator.
func (c *Config) Validate() error {
	if c.Session == "" {
		return errors.New("session is required: the path of the file the session writes")
	}
	if c.ReloadInterval <= 0 {
		return errors.New("reload_interval must be positive")
	}
	_, err := c.parseDestinations()
	return err
}

// parseDestinations validates and decodes the destinations.
func (c *Config) parseDestinations() (map[string]tap.Destination, error) {
	if len(c.Destinations) == 0 {
		return nil, errors.New("destinations is required: the places a session may send to, by name, each with an endpoint")
	}
	destinations := make(map[string]tap.Destination, len(c.Destinations))
	for name, settings := range c.Destinations {
		d, err := tap.NewDestination(name, settings)
		if err != nil {
			return nil, err
		}
		destinations[name] = d
	}
	return destinations, nil
}

// NewFactory creates the factory of the tap extension.
func NewFactory() extension.Factory {
	return extension.NewFactory(Type,
		func() component.Config { return &Config{ReloadInterval: DefaultReloadInterval} },
		func(_ context.Context, set extension.Settings, cfg component.Config) (extension.Extension, error) {
			c := cfg.(*Config)
			destinations, err := c.parseDestinations()
			if err != nil {
				return nil, err
			}
			return &tapExtension{cfg: c, destinations: destinations, logger: set.Logger, telemetry: set.TelemetrySettings}, nil
		},
		component.StabilityLevelDevelopment)
}

type tapExtension struct {
	cfg          *Config
	destinations map[string]tap.Destination
	logger       *zap.Logger
	telemetry    component.TelemetrySettings
	server       *tap.Server
	cancel       context.CancelFunc
	done         chan struct{}
}

// Start implements component.Component.
func (t *tapExtension) Start(startCtx context.Context, host component.Host) error {
	t.server = tap.NewServer()
	t.server.QueueDirectory = t.cfg.QueueDirectory
	t.server.Logger = t.logger
	// A pull destination listens from the start, so a client can connect. It
	// refuses clients until the session file names it.
	for _, d := range t.destinations {
		if !d.IsPull() {
			continue
		}
		l, err := tap.NewListener(d, t.telemetry)
		if err != nil {
			return err
		}
		if err := l.Start(startCtx, host); err != nil {
			t.server.Close()
			return err
		}
		t.server.AddListener(l)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.done = make(chan struct{})
	t.logger.Info("telemetry capture is on: waiting for a session file", zap.String("session", t.cfg.Session))
	go t.watch(ctx)
	return nil
}

// Shutdown implements component.Component.
func (t *tapExtension) Shutdown(context.Context) error {
	if t.cancel == nil {
		if t.server != nil {
			t.server.Close()
		}
		return nil
	}
	t.cancel()
	<-t.done
	t.server.Close()
	return nil
}

// watch reads the file now, and every reload interval, and applies a change.
func (t *tapExtension) watch(ctx context.Context) {
	defer close(t.done)
	var seen *string // The content applied, or reported as invalid, last time.
	t.reload(ctx, &seen)
	ticker := time.NewTicker(t.cfg.ReloadInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			t.reload(ctx, &seen)
		}
	}
}

// reload applies the file's content when it differs from last time. A change
// that is not valid is logged once, and the session that runs keeps running.
func (t *tapExtension) reload(ctx context.Context, seen **string) {
	s, err := readSettings(t.cfg.Session, t.destinations)
	if *seen != nil && **seen == s.raw {
		return // Nothing changed, and an invalid change was reported already.
	}
	raw := s.raw
	*seen = &raw
	if err != nil {
		t.logger.Error("the session file is not valid, the session that runs keeps running", zap.Error(err))
		return
	}
	if !s.active {
		t.server.Stop()
		t.logger.Info("there is no session: the tap sends nothing")
		return
	}
	if err := t.server.Apply(ctx, s.destination, s.processors); err != nil {
		t.logger.Error("the tap could not start the session, the session that runs keeps running", zap.Error(err))
		return
	}
	t.logger.Info("the tap sends a copy of the traces to the session",
		zap.String("destination", s.destination.Name), zap.String("endpoint", s.destination.Endpoint()), zap.Int("processors", len(s.processors)))
}
