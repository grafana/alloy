package docker

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/client"
	"github.com/prometheus/common/config"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/relabel"

	"github.com/grafana/alloy/internal/component"
	types "github.com/grafana/alloy/internal/component/common/config"
	"github.com/grafana/alloy/internal/component/common/loki"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/component/loki/source"
	"github.com/grafana/alloy/internal/component/loki/source/internal/positions"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/useragent"
)

func init() {
	component.Register(component.Registration{
		Name:      "loki.source.docker",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

var userAgent = useragent.Get()

const (
	dockerLabel                = model.MetaLabelPrefix + "docker_"
	dockerLabelContainerPrefix = dockerLabel + "container_"
	dockerLabelContainerID     = dockerLabelContainerPrefix + "id"
	dockerLabelLogStream       = dockerLabelContainerPrefix + "log_stream"
	dockerMaxChunkSize         = 16384
)

// Arguments holds values which are used to configure the loki.source.docker
// component.
type Arguments struct {
	Host             string                  `alloy:"host,attr"`
	Targets          []discovery.Target      `alloy:"targets,attr"`
	ForwardTo        []loki.LogsReceiver     `alloy:"forward_to,attr"`
	Labels           map[string]string       `alloy:"labels,attr,optional"`
	RelabelRules     alloy_relabel.Rules     `alloy:"relabel_rules,attr,optional"`
	HTTPClientConfig *types.HTTPClientConfig `alloy:"http_client_config,block,optional"`
	// Deprecated: RefreshInterval has no effect. It is kept so existing
	// configurations still load.
	RefreshInterval time.Duration `alloy:"refresh_interval,attr,optional"`
}

// GetDefaultArguments return an instance of Arguments with the optional fields
// initialized.
func GetDefaultArguments() Arguments {
	return Arguments{
		HTTPClientConfig: types.CloneDefaultHTTPClientConfig(),
	}
}

// SetToDefault implements syntax.Defaulter.
func (a *Arguments) SetToDefault() {
	*a = GetDefaultArguments()
}

// Validate implements syntax.Validator.
func (a *Arguments) Validate() error {
	if _, err := url.Parse(a.Host); err != nil {
		return fmt.Errorf("failed to parse Docker host %q: %w", a.Host, err)
	}
	// We must explicitly Validate because HTTPClientConfig is squashed and it won't run otherwise
	if a.HTTPClientConfig != nil {
		return a.HTTPClientConfig.Validate()
	}

	return nil
}

var (
	_ component.Component      = (*Component)(nil)
	_ component.DebugComponent = (*Component)(nil)
)

type Component struct {
	opts    component.Options
	metrics *metrics

	mut             sync.RWMutex
	args            Arguments
	scheduler       *source.Scheduler[positions.Entry]
	client          client.APIClient
	pruningDisabled bool
	handler         loki.LogsReceiver
	posFile         positions.Positions
	rcs             []*relabel.Config

	fanout *loki.Fanout
}

// New creates a new loki.source.file component.
func New(o component.Options, args Arguments) (*Component, error) {
	err := os.MkdirAll(o.DataPath, 0o750)
	if err != nil && !os.IsExist(err) {
		return nil, err
	}
	positionsFile, err := positions.New(o.Logger, positions.Config{
		Path: filepath.Join(o.DataPath, "positions.yml"),
	})
	if err != nil {
		return nil, err
	}

	c := &Component{
		opts:      o,
		metrics:   newMetrics(o.Registerer),
		handler:   loki.NewLogsReceiver(),
		scheduler: source.NewScheduler[positions.Entry](),
		fanout:    loki.NewFanout(args.ForwardTo),
		posFile:   positionsFile,
	}

	// Call to Update() to start readers and set receivers once at the start.
	if err := c.Update(args); err != nil {
		return nil, err
	}

	return c, nil
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	cleanupCtx, cancelCleanup := context.WithCancel(ctx)
	var cleanup sync.WaitGroup
	defer func() {
		cancelCleanup()
		cleanup.Wait()

		c.mut.Lock()
		defer c.mut.Unlock()
		c.scheduler.Stop()
		c.posFile.Stop()
	}()

	cleanup.Go(func() {
		c.prunePositions(cleanupCtx)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-cleanupCtx.Done():
				return
			case <-ticker.C:
				c.prunePositions(cleanupCtx)
			}
		}
	})

	// Start consume and fanout loop
	loki.Consume(ctx, c.handler, c.fanout)
	return nil
}

func (c *Component) prunePositions(ctx context.Context) {
	c.mut.RLock()
	cli := c.client
	disabled := c.pruningDisabled
	c.mut.RUnlock()
	if cli == nil || disabled || ctx.Err() != nil {
		return
	}

	var locked bool
	defer func() {
		if locked {
			c.mut.RUnlock()
		}
	}()

	// List after RemoveIf takes its snapshot so new entries and changed
	// checkpoints survive the request. Share the result across label variants.
	liveIdentifiers := sync.OnceValue(func() map[string]struct{} {
		listCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		result, err := cli.ContainerList(listCtx, client.ContainerListOptions{All: true})
		if err != nil {
			if ctx.Err() == nil {
				c.opts.Logger.Warn("could not list Docker containers for positions cleanup", "err", err)
			}
			return nil
		}

		identifiers := make(map[string]struct{}, len(result.Items))
		for _, item := range result.Items {
			identifiers[item.ID] = struct{}{}
			for _, name := range item.Names {
				identifiers[strings.TrimPrefix(name, "/")] = struct{}{}
			}
		}

		// Keep the client current until RemoveIf applies its deletions, without
		// holding the component lock during the Docker request.
		c.mut.RLock()
		locked = true
		if c.pruningDisabled || cli != c.client || listCtx.Err() != nil {
			return nil
		}
		return identifiers
	})

	c.posFile.RemoveIf(func(entry positions.Entry) bool {
		id, ok := strings.CutPrefix(entry.Path, positions.CursorKey(""))
		// Only prune identifiers shaped like full IDs. Retain shorter names and
		// IDs, and check listed names for those that look like full IDs.
		if !ok || len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" {
			return false
		}
		identifiers := liveIdentifiers()
		_, exists := identifiers[id]
		return identifiers != nil && !exists
	})
}

type containerTarget struct {
	containerID string
	// labels is the target's own labels merged with the component's default labels.
	labels      model.LabelSet
	fingerPrint model.Fingerprint
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)

	c.mut.Lock()
	defer c.mut.Unlock()

	c.fanout.UpdateChildren(newArgs.ForwardTo)

	if requiresReset(newArgs, c.args) {
		client, err := newClient(newArgs)
		if err != nil {
			return fmt.Errorf("failed to create docker client: %w", err)
		}

		if c.client != nil && newArgs.Host != c.args.Host {
			// Checkpoints carry no host identity. Once the host changes, the
			// component may have checkpoints from multiple daemons for the
			// rest of its lifetime, even if it returns to the initial host.
			c.pruningDisabled = true
		}
		c.client = client
		c.rcs = alloy_relabel.ComponentToPromRelabelConfigs(newArgs.RelabelRules)
		// Stop all tailers because we need to restart them.
		c.scheduler.Reset()
	}

	defaultLabels := make(model.LabelSet, len(newArgs.Labels))
	for k, v := range newArgs.Labels {
		defaultLabels[model.LabelName(k)] = model.LabelValue(v)
	}

	targets := make([]containerTarget, len(newArgs.Targets))
	for i, target := range newArgs.Targets {
		lbls := target.LabelSet().Merge(defaultLabels)
		targets[i] = containerTarget{
			containerID: string(lbls[dockerLabelContainerID]),
			labels:      lbls,
			fingerPrint: lbls.Fingerprint(),
		}
	}

	// Sorting the targets before filtering ensures consistent filtering of targets
	// when multiple targets share the same containerID.
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].fingerPrint < targets[j].fingerPrint
	})

	source.ReconcileWithDedup(
		c.opts.Logger,
		c.scheduler,
		slices.Values(targets),
		func(target containerTarget) positions.Entry {
			return positions.Entry{Path: target.containerID, Labels: target.labels.String()}
		},
		func(target containerTarget) string {
			return target.containerID
		},
		func(entry positions.Entry, target containerTarget) (source.Source[positions.Entry], error) {
			if entry.Path == "" {
				c.opts.Logger.Debug("docker target did not include container ID label: " + dockerLabelContainerID)
				return nil, source.ErrSkip
			}

			return newTailer(
				c.metrics,
				c.opts.Logger.With("component", "tailer"),
				c.handler,
				c.posFile,
				entry.Path,
				target.labels,
				c.rcs,
				c.client,
				restartBackoff,
			)
		},
	)

	c.args = newArgs
	return nil
}

// DebugInfo returns information about the status of tailed targets.
func (c *Component) DebugInfo() any {
	c.mut.RLock()
	defer c.mut.RUnlock()

	var res readerDebugInfo
	for s := range c.scheduler.Sources() {
		t := s.(*tailer)
		res.TargetsInfo = append(res.TargetsInfo, t.DebugInfo())
	}
	return res
}

type readerDebugInfo struct {
	TargetsInfo []sourceInfo `alloy:"targets_info,block"`
}

type sourceInfo struct {
	ID         string `alloy:"id,attr"`
	LastError  string `alloy:"last_error,attr"`
	Labels     string `alloy:"labels,attr"`
	IsRunning  bool   `alloy:"is_running,attr"`
	ReadOffset string `alloy:"read_offset,attr"`
}

func newClient(args Arguments) (client.APIClient, error) {
	hostURL, err := url.Parse(args.Host)
	if err != nil {
		return nil, err
	}

	opts := []client.Opt{
		client.WithHost(args.Host),
	}

	// There are other protocols than HTTP supported by the Docker daemon, like
	// unix, which are not supported by the HTTP client. Passing HTTP client
	// options to the Docker client makes those non-HTTP requests fail.
	if hostURL.Scheme == "http" || hostURL.Scheme == "https" {
		rt, err := config.NewRoundTripperFromConfig(*args.HTTPClientConfig.Convert(), "docker_sd")
		if err != nil {
			return nil, err
		}
		opts = append(opts,
			client.WithHTTPClient(&http.Client{Transport: rt}),
			client.WithScheme(hostURL.Scheme),
			client.WithHTTPHeaders(map[string]string{
				"User-Agent": userAgent,
			}),
		)
	}

	client, err := client.New(opts...)
	if err != nil {
		return nil, err
	}

	return client, nil
}

func requiresReset(newArgs, oldArgs Arguments) bool {
	return newArgs.Host != oldArgs.Host ||
		!reflect.DeepEqual(newArgs.HTTPClientConfig, oldArgs.HTTPClientConfig) ||
		!reflect.DeepEqual(newArgs.RelabelRules, oldArgs.RelabelRules)
}
