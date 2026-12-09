package deps

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.uber.org/atomic"

	"github.com/grafana/alloy/integration-tests/k8s/harness"
	"github.com/grafana/alloy/integration-tests/k8s/util"
)

// telemetrygenImage is the trace generator of the OpenTelemetry Collector
// contrib repository.
const telemetrygenImage = "ghcr.io/open-telemetry/opentelemetry-collector-contrib/telemetrygen:v0.164.0"

const (
	telemetrygenBaselineSelector = "app=telemetrygen,role=baseline"
	telemetrygenJobSelector      = "app=telemetrygen,role=scenario"
)

// Telemetrygen runs telemetrygen in the cluster: a steady baseline of traces
// from a few services, and scenarios of hard cases, each a Job. A telemetrygen
// run makes one service, so a baseline has a Deployment for each service.
type Telemetrygen struct {
	opts      TelemetrygenOptions
	installed bool
}

// TelemetrygenOptions configures Telemetrygen.
type TelemetrygenOptions struct {
	Namespace string
	// Endpoint is the host:port of the OTLP HTTP receiver to send to, such as
	// "alloy-otel:4318".
	Endpoint string
	// Services are the services of the steady baseline. Each sends 10 traces of
	// 3 spans per second until it is removed.
	Services []string
}

// NewTelemetrygen creates the dependency.
func NewTelemetrygen(opts TelemetrygenOptions) *Telemetrygen {
	return &Telemetrygen{opts: opts}
}

// Name implements harness.Dependency.
func (g *Telemetrygen) Name() string { return "telemetrygen" }

// Install starts the baseline and waits for it.
func (g *Telemetrygen) Install(_ *harness.TestContext) error {
	if g.opts.Namespace == "" || g.opts.Endpoint == "" {
		return fmt.Errorf("telemetrygen needs a namespace and an endpoint")
	}
	for _, service := range g.opts.Services {
		manifest, err := g.baselineManifest(service)
		if err != nil {
			return err
		}
		if err := util.Step("apply telemetrygen baseline "+service, func() error {
			return harness.ApplyManifest(g.opts.Namespace, manifest)
		}); err != nil {
			return err
		}
	}
	g.installed = true
	return util.Step("wait for telemetrygen pods ready", func() error {
		return harness.WaitForReady(g.opts.Namespace, telemetrygenBaselineSelector)
	})
}

// Cleanup implements harness.Dependency.
func (g *Telemetrygen) Cleanup() {
	if !g.installed {
		return
	}
	_ = harness.RunCommandQuiet("kubectl", "--namespace", g.opts.Namespace, "delete",
		"deployment,job", "-l", "app=telemetrygen", "--ignore-not-found=true", "--wait=false")
}

func (g *Telemetrygen) common() []string {
	return []string{"traces", "--otlp-http", "--otlp-insecure", "--otlp-endpoint", g.opts.Endpoint}
}

func (g *Telemetrygen) baselineManifest(service string) (string, error) {
	args := append(g.common(), "--service", service, "--duration", "8760h",
		"--rate", "10", "--workers", "1", "--child-spans", "2")
	return toJSON(map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{
			"name":   "telemetrygen-" + service,
			"labels": map[string]string{"app": "telemetrygen", "role": "baseline"},
		},
		"spec": map[string]any{
			"replicas": 1,
			"selector": map[string]any{"matchLabels": map[string]string{"app": "telemetrygen", "service": service}},
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]string{"app": "telemetrygen", "role": "baseline", "service": service}},
				"spec": map[string]any{"containers": []any{
					map[string]any{"name": "telemetrygen", "image": telemetrygenImage, "args": args},
				}},
			},
		},
	})
}

// jobSeq keeps the names of Jobs apart when a scenario starts several in one second.
var jobSeq atomic.Int64

// Scenario is one run of telemetrygen that makes a hard case.
type Scenario struct {
	Name string
	// Service is the service of the traces it sends.
	Service string
	args    []string
}

// filler returns attributes of kib KiB each, which fill every span (the flag
// can't take a file).
func filler(count, kib int) []string {
	var out []string
	for i := range count {
		out = append(out, "--telemetry-attributes", fmt.Sprintf("filler%d=%q", i, strings.Repeat("x", kib*1024)))
	}
	return out
}

// Errors sends traces of 6 spans that all fail, for d.
func Errors(d time.Duration) Scenario {
	return Scenario{Name: "errors", Service: "failing-service", args: []string{
		"--service", "failing-service", "--duration", d.String(), "--rate", "30", "--workers", "1",
		"--child-spans", "5", "--status-code", "Error"}}
}

// ManySpans sends one trace of n tiny spans.
func ManySpans(n int) Scenario {
	return Scenario{Name: "many-spans", Service: "many-spans", args: []string{
		"--service", "many-spans", "--traces", "1", "--child-spans", strconv.Itoa(n - 1),
		"--rate", "5000", "--batch-size", "500"}}
}

// VerboseSpans sends single-span traces with 50 KiB of attributes, for d.
func VerboseSpans(d time.Duration) Scenario {
	return Scenario{Name: "verbose-spans", Service: "verbose-spans", args: append([]string{
		"--service", "verbose-spans", "--duration", d.String(), "--rate", "20", "--workers", "1",
		"--child-spans", "1", "--batch-size", "5"}, filler(1, 50)...)}
}

// LongTrace sends one trace of 12 spans of spanDuration each, so it lasts
// twelve times that.
func LongTrace(spanDuration time.Duration) Scenario {
	return Scenario{Name: "long-trace", Service: "long-trace", args: []string{
		"--service", "long-trace", "--traces", "1", "--child-spans", "11", "--span-duration", spanDuration.String()}}
}

// Flood sends as much as it can, with many workers, for d, to overflow the
// buffer of a tap.
func Flood(d time.Duration) Scenario {
	return Scenario{Name: "flood", Service: "flood", args: []string{
		"--service", "flood", "--duration", d.String(), "--workers", "20", "--rate", "0",
		"--child-spans", "20", "--batch-size", "200"}}
}

// HugeTrace sends one trace of about mb MB: spans of 500 KB each.
func HugeTrace(mb int) Scenario {
	return Scenario{Name: "huge-trace", Service: "huge-trace", args: append([]string{
		"--service", "huge-trace", "--traces", "1", "--child-spans", strconv.Itoa(mb*2 - 1),
		"--rate", "50", "--batch-size", "2"}, filler(5, 100)...)}
}

// Run starts a scenario as a Job, and returns at once. Wait for it with
// WaitForScenarios.
func (g *Telemetrygen) Run(s Scenario) error {
	manifest, err := toJSON(map[string]any{
		"apiVersion": "batch/v1", "kind": "Job",
		"metadata": map[string]any{
			"name":   fmt.Sprintf("telemetrygen-%s-%d-%d", s.Name, time.Now().Unix()%100000, jobSeq.Add(1)),
			"labels": map[string]string{"app": "telemetrygen", "role": "scenario", "scenario": s.Name},
		},
		"spec": map[string]any{
			"backoffLimit": 0, "ttlSecondsAfterFinished": 3600,
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]string{"app": "telemetrygen", "role": "scenario"}},
				"spec": map[string]any{
					"restartPolicy": "Never",
					"containers": []any{map[string]any{
						"name": "telemetrygen", "image": telemetrygenImage, "args": append(g.common(), s.args...),
					}},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	return harness.RunCommandStdin(manifest, "kubectl", "--namespace", g.opts.Namespace, "create", "-f", "-")
}

// WaitForScenarios blocks until the scenario Jobs complete, or the timeout.
func (g *Telemetrygen) WaitForScenarios(timeout time.Duration) error {
	wait := func() error {
		return harness.RunCommand("kubectl", "--namespace", g.opts.Namespace, "wait", "job",
			"-l", telemetrygenJobSelector, "--for=condition=complete", "--timeout="+timeout.String())
	}
	// A job of an earlier run, in a cluster that was reused, can reach its TTL
	// while kubectl waits for it, which fails with "not found". The second wait
	// lists the jobs again, without that one.
	if err := wait(); err != nil {
		return wait()
	}
	return nil
}

func toJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}
