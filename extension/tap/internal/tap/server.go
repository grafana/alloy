package tap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/exporter/otlphttpexporter"
	"go.opentelemetry.io/collector/pdata/ptrace"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.uber.org/zap"
)

// statsInterval is how often a session reports its own metrics.
const statsInterval = 15 * time.Second

// Server runs the tap's session. The extension tells it what to record and
// where to send, from the files the user and the session write. One session at
// a time.
type Server struct {
	instance string
	// Logger is the collector's logger. The exporters use it, so a failed send
	// is visible. It may be nil.
	Logger *zap.Logger
	// StatsInterval is how often a session reports its metrics. A field so tests can shorten it.
	StatsInterval time.Duration
	// QueueDirectory, when set, holds a persistent queue of the unsent traces,
	// in a stock file_storage extension. A collector that restarts during a
	// session sends what it hadn't sent. The queue is deleted when the session
	// ends or its settings change.
	QueueDirectory string

	mu   sync.Mutex
	sess *session
	// listeners are the pull destinations, by name.
	listeners map[string]*Listener
}

// session is what Apply starts: the processors, and a stock OTLP exporter,
// which has its own queue and retries.
type session struct {
	key  string
	rec  *recording
	exp  exporter.Traces
	mexp exporter.Metrics
	// meters holds what the exporters report about themselves.
	meters  *sdkmetric.MeterProvider
	reader  *sdkmetric.ManualReader
	storage *queueStorage
	started time.Time
	quit    chan struct{}
}

// NewServer creates a server.
func NewServer() *Server {
	instance, _ := os.Hostname()
	return &Server{instance: instance, StatsInterval: statsInterval}
}

// AddListener adds the listener of a pull destination. The server closes it.
func (s *Server) AddListener(l *Listener) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listeners == nil {
		s.listeners = map[string]*Listener{}
	}
	s.listeners[l.Name()] = l
}

// Close ends the session, if any, because the collector shuts down, and stops
// the listeners. A persistent queue stays, for the collector that starts next.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked(false)
	for _, l := range s.listeners {
		l.Close()
	}
}

// Stop ends the session, if any, because the session is over. Its persistent
// queue is deleted, and the clients of a pull destination are disconnected.
func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked(true)
	s.enableOnlyLocked("", nil)
}

// enableOnlyLocked lets the clients of the pull destination name stream with
// these default processors, and disconnects those of the others.
func (s *Server) enableOnlyLocked(name string, processors []Processor) {
	for n, l := range s.listeners {
		if n == name {
			l.Enable(processors)
		} else {
			l.Disable()
		}
	}
}

// Validate reports why processors can't be used, without recording anything.
func Validate(processors []Processor) error {
	sink, _ := consumer.NewTraces(func(context.Context, ptrace.Traces) error { return nil })
	meters := sdkmetric.NewMeterProvider()
	defer func() { _ = meters.Shutdown(context.Background()) }()
	c, err := buildChain(context.Background(), processors, sink, meters)
	if err != nil {
		return err
	}
	c.shutdown(context.Background())
	return nil
}

// Apply starts a session that sends a copy of the traces, through the
// processors, to the destination, over OTLP/HTTP. The same settings again change
// nothing. Other settings replace the session. If the settings are not valid,
// the session that runs keeps running, and the error says why.
//
// A pull destination sends nothing by itself: its clients connect to receive
// the copy, with these processors unless they send their own.
func (s *Server) Apply(ctx context.Context, destination Destination, processors []Processor) error {
	if destination.IsPull() {
		if err := Validate(processors); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.listeners[destination.Name]; !ok {
			return fmt.Errorf("the pull destination %q doesn't listen", destination.Name)
		}
		s.stopLocked(true)
		s.enableOnlyLocked(destination.Name, processors)
		return nil
	}
	if destination.Client.Endpoint == "" {
		return errors.New("the session has no destination")
	}
	key := sessionKey(destination, processors)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.enableOnlyLocked("", nil)
	if s.sess != nil && s.sess.key == key {
		return nil
	}
	if err := Validate(processors); err != nil {
		return err
	}
	s.stopLocked(true) // Other settings replace the session.

	// The stock OTLP/HTTP exporter: its sending queue and retries are the buffer
	// while the receiver is away. TODO: use the collector's own telemetry
	// settings.
	reader := sdkmetric.NewManualReader()
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	var storage *queueStorage
	if s.QueueDirectory != "" {
		removeOtherQueues(s.QueueDirectory, key)
		var err error
		if storage, err = startQueueStorage(ctx, s.QueueDirectory, key); err != nil {
			return err
		}
	}
	exp, mexp, err := newExporters(ctx, s.Logger, destination, meters, storage)
	if err != nil {
		if storage != nil {
			storage.close(false)
		}
		return err
	}
	rec, err := newRecording(processors, exp)
	if err != nil {
		_ = exp.Shutdown(context.Background())
		_ = mexp.Shutdown(context.Background())
		_ = meters.Shutdown(context.Background())
		if storage != nil {
			storage.close(true)
		}
		return err
	}
	sess := &session{key: key, rec: rec, exp: exp, mexp: mexp, meters: meters, reader: reader, storage: storage, started: time.Now(), quit: make(chan struct{})}
	go s.report(sess)
	s.sess = sess
	register(rec)
	return nil
}

// stopLocked ends the session: no new batches, then the queue is closed. With
// removeQueue, the persistent queue is deleted too.
func (s *Server) stopLocked(removeQueue bool) {
	sess := s.sess
	if sess == nil {
		return
	}
	s.sess = nil
	close(sess.quit)
	sess.rec.stop()
	_ = sess.exp.Shutdown(context.Background())
	_ = sess.mexp.Shutdown(context.Background())
	_ = sess.meters.Shutdown(context.Background())
	if sess.storage != nil {
		sess.storage.close(removeQueue)
	}
}

// report sends the session's metrics until it ends.
func (s *Server) report(sess *session) {
	t := time.NewTicker(s.StatsInterval)
	defer t.Stop()
	for {
		select {
		case <-sess.quit:
			return
		case <-t.C:
			// A failure is the exporter's to log and retry. The next report replaces it.
			_ = sess.mexp.ConsumeMetrics(context.Background(), sess.rec.metrics(s.instance, sess.started, sess.reader))
		}
	}
}

// newExporters builds the stock OTLP/HTTP exporters for traces and for the
// metrics the session reports. Their sending queue and retries are the buffer
// while the receiver is away. With storage, the traces' queue is persistent, on
// disk. The exporters report to a meter provider of the session, so their
// metrics travel with the tap's own. TODO: use the collector's own tracer.
func newExporters(ctx context.Context, logger *zap.Logger, destination Destination, meters *sdkmetric.MeterProvider, storage *queueStorage) (exporter.Traces, exporter.Metrics, error) {
	f := otlphttpexporter.NewFactory()
	telemetry := componenttest.NewNopTelemetrySettings()
	telemetry.MeterProvider = meters
	if logger != nil {
		telemetry.Logger = logger
	}
	settings := exporter.Settings{
		ID:                component.NewID(f.Type()),
		TelemetrySettings: telemetry,
		BuildInfo:         component.NewDefaultBuildInfo(),
	}

	tracesCfg := f.CreateDefaultConfig().(*otlphttpexporter.Config)
	tracesCfg.ClientConfig = destination.Client
	var host component.Host
	if storage != nil {
		queue := tracesCfg.QueueConfig.Get()
		queue.StorageID = &storage.id
		queue.Sizer = exporterhelper.RequestSizerTypeBytes
		queue.QueueSize = queueBytes
		host = storage.host()
	} else {
		host = componenttest.NewNopHost()
	}
	exp, err := f.CreateTraces(ctx, settings, tracesCfg)
	if err != nil {
		return nil, nil, err
	}

	metricsCfg := f.CreateDefaultConfig().(*otlphttpexporter.Config)
	metricsCfg.ClientConfig = destination.Client
	// A name of its own keeps its metrics apart from the traces exporter's.
	settings.ID = component.NewIDWithName(f.Type(), "stats")
	mexp, err := f.CreateMetrics(ctx, settings, metricsCfg)
	if err != nil {
		return nil, nil, err
	}
	if err := exp.Start(context.Background(), host); err != nil {
		return nil, nil, err
	}
	if err := mexp.Start(context.Background(), componenttest.NewNopHost()); err != nil {
		_ = exp.Shutdown(context.Background())
		return nil, nil, err
	}
	return exp, mexp, nil
}

func sessionKey(destination Destination, processors []Processor) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|", destination.Name, destination.fingerprint)
	for _, p := range processors {
		config, _ := json.Marshal(p.Config) // Map keys are sorted.
		_, _ = fmt.Fprintf(h, "%s|%s|", p.Name, config)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
