// Package tapreceiver implements the tap receiver: the client of the tap's
// pull destinations. It connects to each endpoint, says what to record, and
// passes what it receives to its pipelines: the spans of the copy to traces
// pipelines, the trace summaries to logs pipelines, and the tap's statistics to
// metrics pipelines. A user runs it on their own computer, for example through
// a kubectl port-forward to each instance.
package tapreceiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configcompression"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	"go.opentelemetry.io/collector/receiver"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/grafana/alloy/extension/tap/internal/tap"
)

// Type is the component type of the receiver.
var Type = component.MustNewType("tap")

// Reconnect delays: after a stream ends, the receiver waits, and waits longer
// each time, up to the maximum.
var (
	minBackoff = time.Second
	maxBackoff = 30 * time.Second
)

// Config is the receiver's configuration.
type Config struct {
	// Endpoints are the taps to connect to, each with the settings of a gRPC
	// client: endpoint, tls, headers, auth, compression... Compression is
	// zstd unless set.
	Endpoints []configgrpc.ClientConfig `mapstructure:"endpoints"`
	// Processors are the settings of the processors the taps apply to the copy,
	// by name, as in the session file. Empty uses the session file's.
	Processors map[string]map[string]any `mapstructure:"processors"`
	// Summaries asks the taps for a summary of every trace, before the
	// processors.
	Summaries bool `mapstructure:"summaries"`
}

// Validate implements component.ConfigValidator.
func (c *Config) Validate() error {
	if len(c.Endpoints) == 0 {
		return errors.New("endpoints is required: the taps to connect to")
	}
	for i, e := range c.Endpoints {
		if e.Endpoint == "" {
			return fmt.Errorf("endpoints[%d]: endpoint is required", i)
		}
	}
	return tap.Validate(tap.ProcessorsFromMap(c.Processors))
}

// NewFactory creates the factory of the tap receiver.
func NewFactory() receiver.Factory {
	return receiver.NewFactory(Type,
		func() component.Config { return &Config{} },
		receiver.WithTraces(func(_ context.Context, set receiver.Settings, cfg component.Config, next consumer.Traces) (receiver.Traces, error) {
			r := shared(set, cfg.(*Config))
			r.traces = next
			return r, nil
		}, component.StabilityLevelDevelopment),
		receiver.WithLogs(func(_ context.Context, set receiver.Settings, cfg component.Config, next consumer.Logs) (receiver.Logs, error) {
			r := shared(set, cfg.(*Config))
			r.logs = next
			return r, nil
		}, component.StabilityLevelDevelopment),
		receiver.WithMetrics(func(_ context.Context, set receiver.Settings, cfg component.Config, next consumer.Metrics) (receiver.Metrics, error) {
			r := shared(set, cfg.(*Config))
			r.metrics = next
			return r, nil
		}, component.StabilityLevelDevelopment),
	)
}

var (
	receiversMu sync.Mutex
	receivers   = map[*Config]*tapReceiver{}
)

// shared returns the one receiver of a configuration, so the traces, logs and
// metrics pipelines it is in share one stream to each tap.
func shared(set receiver.Settings, cfg *Config) *tapReceiver {
	receiversMu.Lock()
	defer receiversMu.Unlock()
	if r, ok := receivers[cfg]; ok {
		return r
	}
	r := &tapReceiver{cfg: cfg, set: set}
	receivers[cfg] = r
	return r
}

type tapReceiver struct {
	cfg *Config
	set receiver.Settings

	traces  consumer.Traces
	logs    consumer.Logs
	metrics consumer.Metrics

	startOnce, stopOnce sync.Once
	cancel              context.CancelFunc
	wg                  sync.WaitGroup
}

// Start connects to every tap. Each is started once, whichever pipeline starts
// the receiver first.
func (r *tapReceiver) Start(_ context.Context, host component.Host) error {
	var err error
	r.startOnce.Do(func() {
		ctx, cancel := context.WithCancel(context.Background())
		r.cancel = cancel
		configure, _ := json.Marshal(tap.Configure{Processors: r.cfg.Processors, Summaries: r.cfg.Summaries})
		for _, e := range r.cfg.Endpoints {
			if e.Compression == "" {
				e.Compression = configcompression.TypeZstd
			}
			var conn *grpc.ClientConn
			conn, err = e.ToClientConn(ctx, host.GetExtensions(), r.set.TelemetrySettings,
				configgrpc.WithGrpcDialOption(grpc.WithDefaultCallOptions(grpc.ForceCodec(tap.Codec{}))))
			if err != nil {
				cancel()
				return
			}
			r.wg.Add(1)
			go func(endpoint string) {
				defer r.wg.Done()
				defer conn.Close()
				r.follow(ctx, conn, endpoint, configure)
			}(e.Endpoint)
		}
	})
	return err
}

// Shutdown closes every stream.
func (r *tapReceiver) Shutdown(context.Context) error {
	r.stopOnce.Do(func() {
		if r.cancel != nil {
			r.cancel()
		}
		r.wg.Wait()
		receiversMu.Lock()
		delete(receivers, r.cfg)
		receiversMu.Unlock()
	})
	return nil
}

// follow keeps a stream open to one tap, and opens it again when it ends.
func (r *tapReceiver) follow(ctx context.Context, conn *grpc.ClientConn, endpoint string, configure []byte) {
	logger := r.set.Logger.With(zap.String("endpoint", endpoint))
	backoff := minBackoff
	for {
		received, err := r.stream(ctx, conn, configure)
		if ctx.Err() != nil {
			return
		}
		if received {
			backoff = minBackoff
		}
		switch status.Code(err) {
		case codes.FailedPrecondition:
			logger.Info("the tap has no session for this destination yet, retrying", zap.Error(err))
		default:
			logger.Warn("the stream from the tap ended, reconnecting", zap.Error(err), zap.Duration("in", backoff))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, maxBackoff)
	}
}

// stream runs one stream: it sends what to record, and passes on what comes
// back until the stream ends. It reports whether anything came back.
func (r *tapReceiver) stream(ctx context.Context, conn *grpc.ClientConn, configure []byte) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s, err := conn.NewStream(ctx, &grpc.StreamDesc{StreamName: tap.MethodSession, ServerStreams: true, ClientStreams: true}, tap.FullMethodSession)
	if err != nil {
		return false, err
	}
	if err := s.SendMsg(&tap.Frame{Tag: tap.TagConfigure, Payload: configure}); err != nil {
		return false, err
	}
	received := false
	for {
		var f tap.Frame
		if err := s.RecvMsg(&f); err != nil {
			return received, err
		}
		received = true
		if err := r.pass(ctx, f); err != nil {
			r.set.Logger.Warn("a frame from the tap couldn't be passed on", zap.Error(err))
		}
	}
}

// pass hands a frame to the pipelines of its signal. A signal without a
// pipeline is dropped.
func (r *tapReceiver) pass(ctx context.Context, f tap.Frame) error {
	switch f.Tag {
	case tap.TagTraces:
		if r.traces == nil {
			return nil
		}
		req := ptraceotlp.NewExportRequest()
		if err := req.UnmarshalProto(f.Payload); err != nil {
			return err
		}
		return r.traces.ConsumeTraces(ctx, req.Traces())
	case tap.TagLogs:
		if r.logs == nil {
			return nil
		}
		req := plogotlp.NewExportRequest()
		if err := req.UnmarshalProto(f.Payload); err != nil {
			return err
		}
		return r.logs.ConsumeLogs(ctx, req.Logs())
	case tap.TagMetrics:
		if r.metrics == nil {
			return nil
		}
		req := pmetricotlp.NewExportRequest()
		if err := req.UnmarshalProto(f.Payload); err != nil {
			return err
		}
		return r.metrics.ConsumeMetrics(ctx, req.Metrics())
	default:
		return fmt.Errorf("unknown frame tag %d", f.Tag)
	}
}
