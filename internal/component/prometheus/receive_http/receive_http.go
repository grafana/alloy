package receive_http

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"sync"

	"github.com/gorilla/mux"
	"github.com/prometheus/client_golang/exp/api/remote"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/storage"
	promremote "github.com/prometheus/prometheus/storage/remote"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component"
	fnet "github.com/grafana/alloy/internal/component/common/net"
	alloyprom "github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/component/prometheus/appenders/adapter"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/labelstore"
	"github.com/grafana/alloy/internal/util"
)

func init() {
	component.Register(component.Registration{
		Name:      "prometheus.receive_http",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

type Arguments struct {
	Server    *fnet.ServerConfig     `alloy:",squash"`
	ForwardTo []storage.AppendableV2 `alloy:"forward_to,attr"`

	// Whether the metric metadata should be passed to the downstream components.
	AppendMetadata bool `alloy:"append_metadata,attr,optional"`
	// Whether the metric type and unit should be added as labels
	EnableTypeAndUnitLabels bool `alloy:"enable_type_and_unit_labels,attr,optional"`
	// Supported remote write protobuf message types. Valid values are "prometheus.WriteRequest" and "io.prometheus.write.v2.Request".
	AcceptedRemoteWriteProtobufMessages []string `alloy:"accepted_remote_write_protobuf_messages,attr,optional"`
	// Whether to accept metrics pushed with the Pushgateway API.
	EnablePushgatewayEndpoint bool `alloy:"enable_pushgateway_endpoint,attr,optional"`
}

// SetToDefault implements syntax.Defaulter.
func (args *Arguments) SetToDefault() {
	*args = Arguments{
		Server:                              fnet.DefaultServerConfig(),
		AcceptedRemoteWriteProtobufMessages: []string{string(remote.WriteV1MessageType)},
	}
}

type Component struct {
	opts               component.Options
	handler            http.Handler
	fanout             *alloyprom.Fanout
	uncheckedCollector *util.UncheckedCollector

	updateMut sync.RWMutex
	args      Arguments
	server    *fnet.TargetServer

	// pushArgs is read by the push handler without updateMut, because Update
	// holds updateMut while a server shutdown waits for in-flight requests.
	pushArgs     atomic.Pointer[Arguments]
	pushSamples  prometheus.Counter
	pushFailures *prometheus.CounterVec
}

func New(opts component.Options, args Arguments) (*Component, error) {
	service, err := opts.GetServiceData(labelstore.ServiceName)
	if err != nil {
		return nil, err
	}
	ls := service.(labelstore.LabelStore)
	fanout := alloyprom.NewFanout(args.ForwardTo, opts.ID, opts.Registerer, ls)

	if args.AppendMetadata && !opts.MinStability.Permits(featuregate.StabilityExperimental) {
		return nil, fmt.Errorf("append_metadata is an experimental feature, and must be enabled by setting the stability.level flag to experimental")
	}
	if args.EnableTypeAndUnitLabels && !opts.MinStability.Permits(featuregate.StabilityExperimental) {
		return nil, fmt.Errorf("enable_type_and_unit_labels is an experimental feature, and must be enabled by setting the stability.level flag to experimental")
	}

	uncheckedCollector := util.NewUncheckedCollector(nil)
	opts.Registerer.MustRegister(uncheckedCollector)

	if len(args.AcceptedRemoteWriteProtobufMessages) == 0 {
		return nil, fmt.Errorf("accepted_remote_write_protobuf_messages must not be empty")
	}

	supportedRemoteWriteProtoMsgs := remote.MessageTypes{}
	for _, version := range args.AcceptedRemoteWriteProtobufMessages {
		switch version {
		case string(remote.WriteV1MessageType):
			supportedRemoteWriteProtoMsgs = append(supportedRemoteWriteProtoMsgs, remote.WriteV1MessageType)
		case string(remote.WriteV2MessageType):
			if !opts.MinStability.Permits(featuregate.StabilityExperimental) {
				return nil, fmt.Errorf("using %q in supported_protocol_versions is an experimental feature, and must be enabled by setting the stability.level flag to experimental", remote.WriteV2MessageType)
			}
			supportedRemoteWriteProtoMsgs = append(supportedRemoteWriteProtoMsgs, remote.WriteV2MessageType)
		default:
			return nil, fmt.Errorf("unsupported protocol version %q: valid values are %q and %q", version, remote.WriteV1MessageType, remote.WriteV2MessageType)
		}
	}

	pushSamples := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_receive_http_pushgateway_samples_total",
		Help: "Total number of samples received with the Pushgateway API.",
	})
	pushFailures := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "prometheus_receive_http_pushgateway_failed_requests_total",
		Help: "Total number of failed requests to the Pushgateway API, by reason.",
	}, []string{"reason"})
	opts.Registerer.MustRegister(pushSamples, pushFailures)

	c := &Component{
		opts: opts,
		handler: promremote.NewWriteHandler(
			opts.Logger,
			opts.Registerer,
			stZeroingAppendable{fanout},
			supportedRemoteWriteProtoMsgs,
			args.EnableTypeAndUnitLabels,
			args.AppendMetadata,
		),
		fanout:             fanout,
		uncheckedCollector: uncheckedCollector,
		pushSamples:        pushSamples,
		pushFailures:       pushFailures,
	}

	if err := c.Update(args); err != nil {
		return nil, err
	}
	return c, nil
}

// Run satisfies the Component interface.
func (c *Component) Run(ctx context.Context) error {
	defer c.fanout.Clear()
	defer func() {
		c.updateMut.Lock()
		defer c.updateMut.Unlock()
		c.shutdownServer()
	}()

	<-ctx.Done()
	c.opts.Logger.Info("terminating due to context done")
	return nil
}

// Update satisfies the Component interface.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)
	if newArgs.EnablePushgatewayEndpoint && !c.opts.MinStability.Permits(featuregate.StabilityExperimental) {
		return fmt.Errorf("enable_pushgateway_endpoint is an experimental feature, and must be enabled by setting the stability.level flag to experimental")
	}

	c.fanout.UpdateChildren(newArgs.ForwardTo)
	c.pushArgs.Store(&newArgs)

	c.updateMut.Lock()
	defer c.updateMut.Unlock()

	// The push endpoint is only mounted when enabled, so toggling it restarts
	// the server.
	serverNeedsUpdate := !reflect.DeepEqual(c.args.Server, newArgs.Server) ||
		c.args.EnablePushgatewayEndpoint != newArgs.EnablePushgatewayEndpoint
	if !serverNeedsUpdate {
		c.args = newArgs
		return nil
	}
	c.shutdownServer()

	s, err := c.createNewServer(newArgs)
	if err != nil {
		return err
	}
	c.server = s

	err = c.server.MountAndRun(func(router *mux.Router) {
		router.Path("/api/v1/metrics/write").Methods(http.MethodPost).Handler(c.handler)
		if newArgs.EnablePushgatewayEndpoint {
			// The Pushgateway API puts the grouping labels in the path, so everything
			// below /metrics/ is routed to the push handler and parsed there.
			router.Path(fmt.Sprintf("/metrics/{%s:.+}", pushPathVar)).
				Methods(http.MethodPost, http.MethodPut).
				HandlerFunc(c.handlePush)
		}
	})
	if err != nil {
		return err
	}

	c.args = newArgs
	return nil
}

func (c *Component) createNewServer(args Arguments) (*fnet.TargetServer, error) {
	// [server.Server] registers new metrics every time it is created. To
	// avoid issues with re-registering metrics with the same name, we create a
	// new registry for the server every time we create one, and pass it to an
	// unchecked collector to bypass uniqueness checking.
	serverRegistry := prometheus.NewRegistry()
	c.uncheckedCollector.SetCollector(serverRegistry)

	s, err := fnet.NewTargetServer(
		c.opts.Logger,
		"prometheus_receive_http",
		serverRegistry,
		args.Server,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create server: %v", err)
	}

	return s, nil
}

// shutdownServer will shut down the currently used server.
// It is not goroutine-safe and an updateMut write lock must be held when it's called.
func (c *Component) shutdownServer() {
	if c.server != nil {
		c.server.StopAndShutdown()
		c.server = nil
	}
}

// stZeroingAppendable removes the start timestamp from every sample. The
// Prometheus write handler always passes it on. Without this wrapper, the
// V1-as-V2 adapter turns it into an extra zero sample. Earlier versions of
// this component did not create these samples, so this wrapper keeps that
// behavior.
type stZeroingAppendable struct {
	storage.AppendableV2
}

func (a stZeroingAppendable) AppenderV2(ctx context.Context) storage.AppenderV2 {
	return stZeroingAppender{a.AppendableV2.AppenderV2(ctx)}
}

type stZeroingAppender struct {
	storage.AppenderV2
}

var _ storage.ExemplarAppenderV2 = stZeroingAppender{}

func (a stZeroingAppender) Append(ref storage.SeriesRef, ls labels.Labels, _, t int64, v float64, h *histogram.Histogram, fh *histogram.FloatHistogram, opts storage.AppendV2Options) (storage.SeriesRef, error) {
	return a.AppenderV2.Append(ref, ls, 0, t, v, h, fh, opts)
}

// AppendExemplars forwards the exemplars to the wrapped appender. The write
// handler requires this method.
func (a stZeroingAppender) AppendExemplars(ref storage.SeriesRef, ls labels.Labels, exemplars []exemplar.Exemplar) (storage.SeriesRef, error) {
	return adapter.AppendExemplars(a.AppenderV2, ref, ls, exemplars)
}
