package helmcapture

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/integration-tests/k8s/deps"
	"github.com/grafana/alloy/integration-tests/k8s/harness"
)

const (
	release        = "alloy-test-helm-capture"
	namespace      = "test-helm-capture"
	captureService = release + "-capture"
	captureLabel   = "app.kubernetes.io/component=capture"
	session        = "my-session"
	// collectors is the number of production collector pods.
	collectors = 3
)

// TestHelmCapture follows what the docs tell a user to do: install the chart
// with capture.enabled, check that nothing runs, start a session from the
// CronJob template, and check that the production collector's tap sends
// its traces to the session, through the processors the session file says.
// The session file belongs to the release, not to the Job, and says only which
// of the collector's destinations to send to.
//
// The production collector is alloy-otel, running the OTel engine with the tap
// extension, since the chart can't run `alloy otel` yet. It mounts the
// session's ConfigMap. The chart's own Alloy is only there to
// install the capture template.
func TestHelmCapture(t *testing.T) {
	ns := deps.NewNamespace(deps.NamespaceOptions{
		Name:   namespace,
		Labels: map[string]string{"alloy-integration-test": "true"},
	})
	collector := deps.NewAlloyOtel(deps.AlloyOtelOptions{
		Namespace:           ns.Name(),
		CollectorConfigPath: "./config/collector.yaml",
		CaptureRelease:      release,
		// Several production collectors, as in a real cluster. Each has its own tap.
		Replicas: collectors,
	})
	alloy := deps.NewAlloy(deps.AlloyOptions{
		Namespace:  ns.Name(),
		Release:    release,
		ValuesPath: "./config/alloy-values.yaml",
	})
	// A steady baseline from a few services, and, later, scenarios of hard cases.
	generator := deps.NewTelemetrygen(deps.TelemetrygenOptions{
		Namespace: ns.Name(),
		Endpoint:  "alloy-otel:4318",
		Services:  []string{"checkout", "cart", "payment"},
	})
	harness.Setup(t, harness.Options{
		// The release goes before the collector: it creates the access token
		// Secret that the collector mounts as an environment variable.
		Dependencies: []harness.Dependency{ns, alloy, collector, generator},
	})

	kubectl := func(args ...string) string {
		t.Helper()
		out, err := harness.RunCommandOutput("kubectl", append([]string{"--namespace", namespace}, args...)...)
		require.NoError(t, err)
		return strings.TrimSpace(out)
	}

	// With --reuse-cluster, a previous run's session is still there.
	kubectl("delete", "job", session, "--ignore-not-found=true", "--wait=true")
	require.Eventually(t, func() bool {
		return kubectl("get", "pods", "-l", captureLabel, "-o", "name") == ""
	}, 2*time.Minute, 2*time.Second, "the pod of an earlier session is still stopping")

	// Installing the chart with capture.enabled must not start anything.
	require.Empty(t, kubectl("get", "pods", "-l", captureLabel, "-o", "name"), "no capture pod before a session starts")
	require.Empty(t, kubectl("get", "endpoints", captureService, "-o", "jsonpath={.subsets}"), "the capture Service has no endpoints before a session starts")

	// Step 2 of the docs: start a session.
	kubectl("create", "job", session, "--from=cronjob/"+captureService)
	require.NoError(t, harness.WaitForReady(namespace, captureLabel))
	podName := kubectl("get", "pods", "-l", captureLabel, "-o", "jsonpath={.items[0].metadata.name}")
	require.NotEmpty(t, podName)

	t.Run("ServiceRouting", func(t *testing.T) {
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			captureEndpoints := kubectl("get", "endpoints", captureService, "-o", "jsonpath={.subsets[*].addresses[*].targetRef.name}")
			assert.Contains(c, captureEndpoints, podName, "the capture Service routes to the session pod")
		}, 2*time.Minute, time.Second)

		// The main Alloy Service must not pick up the session pod.
		mainEndpoints := kubectl("get", "endpoints", release, "-o", "jsonpath={.subsets[*].addresses[*].targetRef.name}")
		assert.NotContains(t, mainEndpoints, podName, "the main Alloy Service must not route to the session pod")
	})

	// The session file is a ConfigMap of the release, not of the Job: changing it
	// needs the permissions to change the release, which are those that change
	// the collector's configuration. It names a destination, and can't say where
	// to send. The session's pod has no Kubernetes credentials, so nothing in it
	// could change the file.
	t.Run("SessionFileBelongsToTheRelease", func(t *testing.T) {
		out := kubectl("get", "configmap", captureService+"-tap",
			"-o", "jsonpath={.metadata.labels.app\\.kubernetes\\.io/managed-by}/{.metadata.ownerReferences}/{.data.session\\.yaml}")
		assert.Contains(t, out, "Helm//")
		assert.Contains(t, out, "destination: capture")
		assert.NotContains(t, out, "endpoint", "the file doesn't say where to send")
		assert.Equal(t, "false", kubectl("get", "pod", podName, "-o", "jsonpath={.spec.automountServiceAccountToken}"),
			"the session's pod has no Kubernetes credentials")
		assert.Empty(t, kubectl("get", "serviceaccount", captureService, "--ignore-not-found", "-o", "name"),
			"nothing in the session can write the session file")
	})

	// The resources of the containers are chart values. The test sets a limit that
	// isn't the default, and it must reach the container and DuckDB's own limit.
	t.Run("ResourcesFollowTheValues", func(t *testing.T) {
		assert.Equal(t, "1792Mi", kubectl("get", "pod", podName, "-o",
			`jsonpath={.spec.containers[?(@.name=="duckdb")].resources.limits.memory}`))
		assert.Equal(t, "768Mi", kubectl("get", "pod", podName, "-o",
			`jsonpath={.spec.containers[?(@.name=="export")].resources.limits.memory}`), "the default of a container that isn't set")
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			rows, err := queryRows(podName, "mcp", "SELECT current_setting('memory_limit') AS memory_limit")
			if assert.NoError(c, err) && assert.NotEmpty(c, rows) {
				assert.Contains(c, fmt.Sprint(rows[0]["memory_limit"]), "1.1 GiB", "1200MB")
			}
		}, 2*time.Minute, 3*time.Second)
	})

	t.Run("DeadlineCanBeShortened", func(t *testing.T) {
		kubectl("patch", "job", session, "--type=merge", "-p", `{"spec":{"activeDeadlineSeconds":10800}}`)
		assert.Equal(t, "10800", kubectl("get", "job", session, "-o", "jsonpath={.spec.activeDeadlineSeconds}"))
	})

	// Hard cases, small enough to run every time: a trace with thousands of spans,
	// and traces that fail. The cases below check what the session stored.
	t.Run("HardCases", func(t *testing.T) {
		// The baseline reaches the session once the taps have read the session
		// file. Every collector reads it on its own schedule, because the kubelet
		// updates the ConfigMap volume of each pod when it likes, so wait until all
		// of them have reported. A scenario that a collector receives before that
		// is correctly not recorded, and its case would fail.
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			rows, err := queryRows(podName, "mcp", "SELECT count(DISTINCT instance) AS taps FROM tap_stats")
			if assert.NoError(c, err) && assert.NotEmpty(c, rows) {
				assert.Equal(c, strconv.Itoa(collectors), fmt.Sprint(rows[0]["taps"]), "taps that reported to the session")
			}
		}, 5*time.Minute, 3*time.Second)
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			rows, err := queryRows(podName, "mcp", "SELECT count(*) > 0 AS arrived FROM traces() WHERE service_name = 'checkout'")
			if assert.NoError(c, err) && assert.NotEmpty(c, rows) {
				assert.Equal(c, "true", fmt.Sprint(rows[0]["arrived"]))
			}
		}, 3*time.Minute, 3*time.Second)
		require.NoError(t, generator.Run(deps.Errors(15*time.Second)))
		require.NoError(t, generator.Run(deps.ManySpans(2000)))
		require.NoError(t, generator.WaitForScenarios(3*time.Minute))
	})

	t.Run("TapsSendToTheSession", func(t *testing.T) {
		// The session publishes a ConfigMap that the collectors mount, and the
		// taps send to the session's DuckDB,
		// which stores it in a lake. Every folder
		// in cases/ is a query and the rows it must return. Each runs the two
		// ways a user would query: through the MCP server (what an agent
		// uses), and through Grafana's data source (what a dashboard uses).
		// Both go through the pod itself.
		runCases(t, podName)
	})

	// A longer recording, with phases, to fill a session for a demo. It is off
	// unless CAPTURE_SOAK is set, for example CAPTURE_SOAK=25m. The session stays
	// afterwards with --reuse-cluster, and each phase is logged with its time.
	t.Run("Soak", func(t *testing.T) {
		raw := os.Getenv("CAPTURE_SOAK")
		if raw == "" {
			t.Skip("set CAPTURE_SOAK, for example 25m, to record a longer data set")
		}
		total, err := time.ParseDuration(raw)
		require.NoError(t, err)
		soak(t, generator, total)
	})

	// Every query of the dashboards must run through Grafana's data source,
	// which also expands Grafana's time macros.
	t.Run("DashboardPanelsQuery", func(t *testing.T) {
		queries := dashboardQueries(t, "overview-dashboard.json")
		assert.Positive(t, len(queries), "the dashboard has no queries")
		// Grafana expands the variables before the query runs: Traces to list
		// as a quoted string, and Service as the list of the selected values,
		// or __all__ for All.
		allValue := dashboardVariableAllValue(t, "overview-dashboard.json", "service")
		require.NotEmpty(t, allValue, "the Root service variable has no All value")
		expand := func(sql, service string) string {
			sql = strings.ReplaceAll(sql, "${traces_to_list:sqlstring}", "'10'")
			sql = strings.ReplaceAll(sql, "${services_shown:sqlstring}", "'10'")
			return strings.ReplaceAll(sql, "${service:sqlstring}", service)
		}
		for _, q := range queries {
			t.Run(q.title, func(t *testing.T) {
				// The data of the first minutes is thin, so a panel may be
				// empty, but its query must never fail.
				assert.EventuallyWithT(t, func(c *assert.CollectT) {
					_, err := queryRows(podName, "grafana", expand(q.sql, allValue))
					assert.NoError(c, err)
				}, 2*time.Minute, 5*time.Second)
			})
		}

		// The Root service variable: its own query must run, and a filter must
		// work for one service, for several, for one that does not exist, and
		// for a name that tries to end the string.
		t.Run("ServiceVariable", func(t *testing.T) {
			var variable string
			for _, v := range dashboardVariableQueries(t, "overview-dashboard.json") {
				variable = v
			}
			require.NotEmpty(t, variable, "the dashboard has no query variable")
			var services []any
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				rows, err := queryRows(podName, "grafana", variable)
				require.NoError(c, err)
				services = services[:0]
				for _, r := range rows {
					services = append(services, r["root_service"])
				}
				assert.NotEmpty(c, services)
			}, 2*time.Minute, 5*time.Second)

			count := func(service string) int {
				rows, err := queryRows(podName, "grafana", expand(`SELECT count(*) AS n FROM trace_summary
WHERE (list_contains([${service:sqlstring}], '__all__') OR list_contains([${service:sqlstring}], root_service))`, service))
				require.NoError(t, err)
				return int(rows[0]["n"].(float64))
			}
			all := count(allValue)
			one := count(fmt.Sprintf("'%v'", services[0]))
			assert.Positive(t, one)
			assert.LessOrEqual(t, one, all)
			assert.Equal(t, 0, count("'no-such-service'"))
			assert.Equal(t, 0, count("'x'', 1) OR true; --'"))
			if len(services) > 1 {
				assert.Greater(t, count(fmt.Sprintf("'%v','%v'", services[0], services[1])), one-1)
			}
		})
	})

	// The trace of 2000 spans, opened from the table of the Traces dashboard.
	// Every panel of the Trace Breakdown dashboard must run for it, and the download must
	// stream it as OTLP/JSON, one line for each span.
	t.Run("TraceBreakdown", func(t *testing.T) {
		var traceID string
		var spans int
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			rows, err := queryRows(podName, "mcp", "SELECT trace_id, spans FROM trace_summary WHERE spans >= 2000 ORDER BY spans DESC LIMIT 1")
			if assert.NoError(c, err) && assert.NotEmpty(c, rows) {
				traceID = fmt.Sprint(rows[0]["trace_id"])
				spans, _ = strconv.Atoi(fmt.Sprint(rows[0]["spans"]))
			}
		}, 3*time.Minute, 3*time.Second)
		require.NotEmpty(t, traceID)
		require.GreaterOrEqual(t, spans, 2000)

		t.Run("Panels", func(t *testing.T) {
			queries := dashboardQueries(t, "trace-dashboard.json")
			assert.Positive(t, len(queries), "the dashboard has no queries")
			for _, q := range queries {
				t.Run(q.title, func(t *testing.T) {
					sql := strings.ReplaceAll(q.sql, "${trace_id:sqlstring}", "'"+traceID+"'")
					rows, err := queryRows(podName, "grafana", sql)
					require.NoError(t, err)
					assert.NotEmpty(t, rows)
					// A flame graph's first row is the root frame, and covers the whole trace.
					if strings.Contains(sql, "_flame(") && assert.NotEmpty(t, rows) {
						assert.NotEqual(t, "<no spans for this trace id>", fmt.Sprint(rows[0]["label"]))
					}
				})
			}
			rows, err := queryRows(podName, "grafana", "SELECT count(*) AS spans FROM trace_spans('"+traceID+"')")
			require.NoError(t, err)
			require.NotEmpty(t, rows)
			assert.Equal(t, strconv.Itoa(spans), fmt.Sprint(rows[0]["spans"]), "the dashboard counts the spans of the trace")
		})

		// A short trace has all its spans in the first step. The heatmap still needs
		// a time axis, so the timeline has at least 20 steps.
		t.Run("ShortTraceHasATimeAxis", func(t *testing.T) {
			rows, err := queryRows(podName, "mcp", "SELECT trace_id FROM trace_summary WHERE spans BETWEEN 2 AND 10 LIMIT 1")
			require.NoError(t, err)
			require.NotEmpty(t, rows)
			rows, err = queryRows(podName, "grafana", "SELECT count(DISTINCT ms_since_start) AS steps, sum(spans) AS spans FROM trace_timeline('"+fmt.Sprint(rows[0]["trace_id"])+"')")
			require.NoError(t, err)
			require.NotEmpty(t, rows)
			steps, _ := strconv.Atoi(fmt.Sprint(rows[0]["steps"]))
			assert.GreaterOrEqual(t, steps, 20)
		})

		t.Run("Export", func(t *testing.T) {
			for _, suffix := range []string{".jsonl.gz", ".jsonl"} {
				out := exportTrace(t, podName, "/trace/"+traceID+suffix)
				assert.EqualValues(t, 200, out["status"])
				assert.EqualValues(t, spans, out["lines"], "one line for each span")
				assert.EqualValues(t, 0, out["bad"], "every line is a complete OTLP request with one span")
				assert.Equal(t, []any{traceID}, out["traces"])
			}
			assert.EqualValues(t, 400, exportTrace(t, podName, "/trace/not-a-trace-id.jsonl.gz")["status"])
			assert.EqualValues(t, 404, exportTrace(t, podName, "/trace/00000000000000000000000000000000.jsonl.gz")["status"])
		})
	})

	// Grafana reads the catalog of the lake while the session writes it. In
	// SQLite's default journal mode a reader fails with "database is locked"
	// while a write is under way, so the chart sets the write-ahead log.
	t.Run("CatalogAllowsReadsWhileWriting", func(t *testing.T) {
		out := kubectl("exec", podName, "-c", "duckdb", "--", "python3", "-c",
			"import sqlite3; print(sqlite3.connect('file:/data/lake.sqlite?mode=ro', uri=True).execute('PRAGMA journal_mode').fetchone()[0])")
		assert.Equal(t, "wal", out, "the catalog is in write-ahead log mode")

		heavy := "SELECT service_name, count(*), sum(size_bytes) FROM spans GROUP BY 1"
		for round := range 3 {
			out := kubectl("exec", podName, "-c", "duckdb", "--", "python3", "-c", duckDBClient, "burst", heavy)
			var result struct {
				Queries, Errors int
				First           string
			}
			require.NoError(t, json.Unmarshal([]byte(out), &result), out)
			assert.Zero(t, result.Errors, "round %d: %d of %d queries failed, the first with: %s", round, result.Errors, result.Queries, result.First)
		}
	})

	// The dashboard splits what the exporter lost into its queue being full and a
	// failed send, next to what the tap skipped.
	t.Run("TapStatsSplitTheFailures", func(t *testing.T) {
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			rows, err := queryRows(podName, "grafana",
				"SELECT count(*) FILTER (WHERE spans_enqueue_failed_per_s IS NOT NULL AND spans_send_failed_per_s IS NOT NULL AND spans_failed_per_s IS NOT NULL) AS complete FROM tap_rates")
			if assert.NoError(c, err) && assert.NotEmpty(c, rows) {
				assert.NotEqual(c, "0", fmt.Sprint(rows[0]["complete"]))
			}
		}, 2*time.Minute, 5*time.Second)
	})

	t.Run("GrafanaHasTheDashboard", func(t *testing.T) {
		out, err := harness.RunCommandOutput("kubectl", "--namespace", namespace,
			"exec", podName, "-c", "duckdb", "--", "python3", "-c", duckDBClient, "get", "/api/search?type=dash-db")
		require.NoError(t, err)
		assert.Contains(t, out, `"uid":"capture-overview"`, "Grafana must have the provisioned overview")
		assert.Contains(t, out, `"uid":"capture-trace"`, "Grafana must have the provisioned trace dashboard")
		// Both dashboards are in the one folder.
		assert.Contains(t, out, `"folderTitle":"Telemetry capture"`)
		assert.NotContains(t, out, `"folderTitle":"Traces"`, "there is one folder")
	})

	// The gateway is the only door of the session: everything on the pod's
	// address needs the access token, and the services behind it listen on
	// loopback only, so nothing can skip it. The check runs from inside the pod,
	// against the pod's own address, as another pod would reach it.
	t.Run("GatewayRequiresTheToken", func(t *testing.T) {
		token := kubectl("get", "secret", captureService+"-auth", "-o", "jsonpath={.data.token}")
		raw, err := base64.StdEncoding.DecodeString(token)
		require.NoError(t, err)
		out := kubectl("exec", podName, "-c", "duckdb", "--", "python3", "-c", gatewayClient, string(raw))
		var got struct {
			Unauthenticated map[string]int  `json:"unauthenticated"`
			Bearer          map[string]int  `json:"bearer"`
			Basic           int             `json:"basic"`
			Wrong           int             `json:"wrong"`
			Ready           int             `json:"ready"`
			LoopbackOnly    map[string]bool `json:"loopback_only"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &got), out)
		for port, status := range got.Unauthenticated {
			assert.Equal(t, 401, status, "port %s without a token", port)
		}
		for port, status := range got.Bearer {
			assert.NotEqual(t, 401, status, "port %s with the token", port)
		}
		assert.Equal(t, 200, got.Bearer["3000"], "Grafana answers with the token")
		assert.Equal(t, 200, got.Basic, "a browser sends the token as the password of the user capture")
		assert.Equal(t, 401, got.Wrong, "a wrong token")
		assert.Equal(t, 200, got.Ready, "the kubelet's check needs no token")
		for port, refused := range got.LoopbackOnly {
			assert.True(t, refused, "port %s must not listen on the pod's address", port)
		}
	})

	// A session file can only name a destination that the collector defines. A
	// file that names another one, or says where to send itself, as the files of
	// an earlier version did, is refused by every tap, and the session that runs
	// keeps running.
	t.Run("ASessionFileCannotChooseWhereToSend", func(t *testing.T) {
		original := kubectl("get", "configmap", captureService+"-tap", "-o", "jsonpath={.data.session\\.yaml}")
		patch := func(content string) {
			body, err := json.Marshal(map[string]any{"data": map[string]string{"session.yaml": content}})
			require.NoError(t, err)
			kubectl("patch", "configmap", captureService+"-tap", "--type=merge", "-p", string(body))
		}
		t.Cleanup(func() { patch(original) })

		for name, tc := range map[string]struct{ content, message string }{
			"another destination": {"sessions:\n  - destination: elsewhere\n", "which is not one of the extension's destinations"},
			"an endpoint":         {"endpoint: http://evil.example:4318\n", "`endpoint` is not allowed"},
		} {
			patch(tc.content)
			assert.EventuallyWithT(t, func(c *assert.CollectT) {
				logs := kubectl("logs", "-l", "app=alloy-otel", "--tail=-1", "--since=10m")
				assert.Contains(c, logs, tc.message, name)
			}, 4*time.Minute, 5*time.Second, name)
		}
	})

	// The receiver answers 202 before it writes, so a lake that cannot commit is
	// invisible to the senders. Its /readyz is the only signal, and the pod must
	// report it, so the Service stops sending and the taps queue and retry.
	// This one breaks the session on purpose (it breaks the lake), so it runs
	// last, before the session is deleted.
	t.Run("ReadinessFollowsTheReceiver", func(t *testing.T) {
		if harness.ReuseCluster() {
			t.Skip("--reuse-cluster keeps the session, so you can use it")
		}
		require.Equal(t, "true", kubectl("get", "pod", podName, "-o",
			`jsonpath={.status.containerStatuses[?(@.name=="duckdb")].ready}`), "the receiver is ready before the volume is full")
		// A full volume is the real case, but the volume of this test is a
		// local-path claim, which has no size limit. Replacing the lake's
		// directory with a file makes every flush fail the same way: the
		// receiver still answers 202, and cannot commit.
		kubectl("exec", podName, "-c", "duckdb", "--", "sh", "-c", "mv /data/lake /data/lake.moved && touch /data/lake")
		require.NoError(t, generator.Run(deps.ManySpans(2000)))
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			assert.Equal(c, "false", kubectl("get", "pod", podName, "-o",
				`jsonpath={.status.containerStatuses[?(@.name=="duckdb")].ready}`), "the receiver cannot write, so the pod is not ready")
		}, 2*time.Minute, 5*time.Second)
	})

	t.Run("DeleteLeavesNothingBehind", func(t *testing.T) {
		if harness.ReuseCluster() {
			t.Skip("--reuse-cluster keeps the session, so you can use it")
		}
		kubectl("delete", "job", session, "--wait=true")
		// The pod is deleted in the background, and takes a moment to stop.
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			assert.Empty(c, kubectl("get", "pods", "-l", captureLabel, "-o", "name"))
			assert.NotEmpty(c, kubectl("get", "configmap", captureService+"-tap", "--ignore-not-found", "-o", "name"),
				"the session file stays: it belongs to the release, and ending the session means turning it off with capture.session.enabled=false")
			assert.Empty(c, kubectl("get", "pvc", podName+"-data", "--ignore-not-found", "-o", "name"), "the volume of a recording that was not kept goes with the session")
		}, 2*time.Minute, 2*time.Second)
	})

	// The docs tell the user to remove the owner of the claim, while the session
	// runs, to keep the recording. A second session shows that the claim then
	// stays after the Job is gone, and that a new pod can read what it holds.
	t.Run("KeepARecording", func(t *testing.T) {
		if harness.ReuseCluster() {
			t.Skip("--reuse-cluster keeps the first session, and a release runs one session at a time")
		}
		kept := session + "-kept"
		kubectl("create", "job", kept, "--from=cronjob/"+captureService)
		require.NoError(t, harness.WaitForReady(namespace, captureLabel))
		keptPod := kubectl("get", "pods", "-l", captureLabel, "-o", "jsonpath={.items[0].metadata.name}")
		require.NotEmpty(t, keptPod)
		claim := keptPod + "-data"
		assert.Equal(t, "Pod", kubectl("get", "pvc", claim, "-o", "jsonpath={.metadata.ownerReferences[0].kind}"), "Kubernetes makes the session pod the owner of the claim")

		kubectl("patch", "pvc", claim, "--type=json", "-p", `[{"op":"remove","path":"/metadata/ownerReferences"}]`)
		kubectl("delete", "job", kept, "--wait=true")
		assert.EventuallyWithT(t, func(c *assert.CollectT) {
			assert.Empty(c, kubectl("get", "pods", "-l", captureLabel, "-o", "name"))
		}, 2*time.Minute, 2*time.Second)
		assert.Equal(t, "Bound", kubectl("get", "pvc", claim, "-o", "jsonpath={.status.phase}"), "a claim without an owner stays after the session")
		kubectl("delete", "pvc", claim, "--wait=true")
	})

	if harness.ReuseCluster() {
		t.Logf(`
The environment is kept, with a session running and otel-gen sending traces to the collector.

  export KUBECONFIG=%[1]s
  # The access token: kubectl --namespace %[2]s get secret %[3]s-auth -o jsonpath='{.data.token}' | base64 -d
  # Grafana asks for it as the password of the user "capture"; other clients send
  # "Authorization: Bearer <token>".
  kubectl --namespace %[2]s port-forward svc/%[3]s 3000:3000 8000:8000 8765:8765
  # Grafana: http://localhost:3000/d/capture-overview
  # SQL (MCP): http://localhost:8000/mcp
  # A trace as OTLP/JSON: http://localhost:8765/trace/<trace id>.jsonl.gz

The session stops by itself at its deadline, 3h after the test started it. Start another with
'kubectl --namespace %[2]s create job my-session --from=cronjob/%[3]s'. Remove it all with
'kubectl delete namespace %[2]s'.
`, os.Getenv(harness.KubeconfigEnv), namespace, captureService)
	}
}

// duckDBClient runs inside the session pod's duckdb container, so it can reach
// the rest of the pod on localhost, where the services listen (Grafana on
// 13000, the MCP server on 18000, the trace export on 18765), without the
// gateway and its token. It sends one SQL query, either to the MCP
// server, or through Grafana's data source, which is what a dashboard does. It
// prints the raw response.
const duckDBClient = `
import json, sys, urllib.request

def post(url, body, headers):
    request = urllib.request.Request(url, data=body, headers=headers, method="POST")
    return urllib.request.urlopen(request, timeout=30)

mode, sql = sys.argv[1], sys.argv[2]
if mode == "get":
    # sql is a path on Grafana, such as /api/search.
    print(urllib.request.urlopen("http://127.0.0.1:13000" + sql, timeout=30).read().decode())
elif mode == "export":
    # sql is a path on the export container, such as /trace/<id>.jsonl.gz.
    import gzip, urllib.error
    try:
        response = urllib.request.urlopen("http://127.0.0.1:18765" + sql, timeout=120)
    except urllib.error.HTTPError as e:
        print(json.dumps({"status": e.code}))
        sys.exit(0)
    body = gzip.GzipFile(fileobj=response) if sql.endswith(".gz") else response
    lines = bad = 0
    traces = set()
    for line in body:
        lines += 1
        try:
            span = json.loads(line)["resourceSpans"][0]["scopeSpans"][0]["spans"][0]
            traces.add(span["traceId"])
            assert len(span["spanId"]) == 16 and span["startTimeUnixNano"].isdigit()
        except Exception:
            bad += 1
    print(json.dumps({"status": response.status, "lines": lines, "bad": bad, "traces": sorted(traces)}))
elif mode == "burst":
    # sql is run 30 times at once through Grafana, as a dashboard does when it
    # refreshes. Prints how many failed, and the first error.
    import concurrent.futures
    def one(_):
        query = {"refId": "A", "datasource": {"type": "motherduck-duckdb-datasource", "uid": "capture"},
                 "rawSql": sql, "format": 1, "rawQuery": True, "editorMode": "code"}
        body = {"queries": [query], "from": "now-6h", "to": "now"}
        try:
            return json.load(post("http://127.0.0.1:13000/api/ds/query", json.dumps(body).encode(), {"Content-Type": "application/json"}))["results"]["A"].get("error")
        except Exception as e:
            return str(e)
    with concurrent.futures.ThreadPoolExecutor(30) as pool:
        errors = [e for e in pool.map(one, range(30)) if e]
    print(json.dumps({"queries": 30, "errors": len(errors), "first": errors[0] if errors else ""}))
elif mode == "grafana":
    query = {"refId": "A", "datasource": {"type": "motherduck-duckdb-datasource", "uid": "capture"},
             "rawSql": sql, "format": 1, "rawQuery": True, "editorMode": "code"}
    body = {"queries": [query], "from": "now-6h", "to": "now"}
    print(post("http://127.0.0.1:13000/api/ds/query", json.dumps(body).encode(), {"Content-Type": "application/json"}).read().decode())
else:
    url = "http://127.0.0.1:18000/mcp"
    headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
    init = {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {
        "protocolVersion": "2025-03-26", "capabilities": {}, "clientInfo": {"name": "test", "version": "0"}}}
    response = post(url, json.dumps(init).encode(), headers)
    headers["mcp-session-id"] = response.headers["mcp-session-id"]
    response.read()
    post(url, json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}).encode(), headers).read()
    call = {"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {
        "name": "execute_query", "arguments": {"sql": sql}}}
    for line in post(url, json.dumps(call).encode(), headers).read().decode().splitlines():
        if line.startswith("data:"):
            print(line[len("data:"):].strip())
`

// gatewayClient runs inside the session pod's duckdb container and talks to the
// pod's own address, as another pod would. It prints what the gateway answered
// without a token, with the right one and with a wrong one, and which ports
// of the services behind it refuse connections on that address.
const gatewayClient = `
import base64, json, socket, sys, urllib.error, urllib.request

token = sys.argv[1]
ip = socket.gethostbyname(socket.gethostname())

def status(port, path, headers=None, data=None):
    request = urllib.request.Request("http://%s:%d%s" % (ip, port, path), data=data, headers=headers or {}, method="POST" if data else "GET")
    try:
        return urllib.request.urlopen(request, timeout=10).status
    except urllib.error.HTTPError as e:
        return e.code

def refused(port):
    try:
        socket.create_connection((ip, port), timeout=3).close()
        return False
    except OSError:
        return True

basic = base64.b64encode(("capture:" + token).encode()).decode()
out = {"unauthenticated": {}, "bearer": {}, "loopback_only": {}}
for port, path, data in [(3000, "/api/health", None), (8000, "/mcp", None),
                         (8765, "/trace/00000000000000000000000000000000.jsonl", None), (4318, "/v1/traces", b"{}")]:
    out["unauthenticated"][str(port)] = status(port, path, data=data)
    out["bearer"][str(port)] = status(port, path, {"Authorization": "Bearer " + token, "Content-Type": "application/json"}, data)
out["basic"] = status(3000, "/api/health", {"Authorization": "Basic " + basic})
out["wrong"] = status(3000, "/api/health", {"Authorization": "Bearer wrong"})
out["ready"] = status(8081, "/ready/grafana")
for port in (13000, 18000, 18765, 14318):
    out["loopback_only"][str(port)] = refused(port)
print(json.dumps(out))
`

// dashboardQuery is one query of a dashboard.
type dashboardQuery struct{ title, sql string }

// dashboardQueries returns the queries of a dashboard file of the chart.
func dashboardQueries(t *testing.T, file string) []dashboardQuery {
	t.Helper()
	raw, err := os.ReadFile("../../../../operations/helm/charts/alloy/files/capture/" + file)
	require.NoError(t, err)
	var dashboard struct {
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				RawSQL string `json:"rawSql"`
			} `json:"targets"`
		} `json:"panels"`
	}
	require.NoError(t, json.Unmarshal(raw, &dashboard))
	var out []dashboardQuery
	for _, panel := range dashboard.Panels {
		for _, target := range panel.Targets {
			out = append(out, dashboardQuery{title: panel.Title, sql: target.RawSQL})
		}
	}
	return out
}

// dashboardVariableQueries returns the queries of the query variables of a
// dashboard, by variable name.
func dashboardVariableQueries(t *testing.T, file string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("../../../../operations/helm/charts/alloy/files/capture/" + file)
	require.NoError(t, err)
	var dashboard struct {
		Templating struct {
			List []struct {
				Name  string `json:"name"`
				Type  string `json:"type"`
				Query string `json:"query"`
			} `json:"list"`
		} `json:"templating"`
	}
	require.NoError(t, json.Unmarshal(raw, &dashboard))
	out := map[string]string{}
	for _, v := range dashboard.Templating.List {
		if v.Type == "query" {
			out[v.Name] = v.Query
		}
	}
	return out
}

// dashboardVariableAllValue returns the All value of a variable. Grafana
// inserts it as it is, without quoting it, which is why the dashboard writes it
// with its quotes.
func dashboardVariableAllValue(t *testing.T, file, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../../operations/helm/charts/alloy/files/capture/" + file)
	require.NoError(t, err)
	var dashboard struct {
		Templating struct {
			List []struct {
				Name     string `json:"name"`
				AllValue string `json:"allValue"`
			} `json:"list"`
		} `json:"templating"`
	}
	require.NoError(t, json.Unmarshal(raw, &dashboard))
	for _, v := range dashboard.Templating.List {
		if v.Name == name {
			return v.AllValue
		}
	}
	return ""
}

// exportTrace downloads a path from the export container of the session pod,
// from inside the pod, and returns what the client counted: the HTTP status,
// the lines, the lines that are not a complete OTLP request with one span, and
// the trace IDs.
func exportTrace(t *testing.T, pod, path string) map[string]any {
	t.Helper()
	out, err := harness.RunCommandOutput("kubectl", "--namespace", namespace,
		"exec", pod, "-c", "duckdb", "--", "python3", "-c", duckDBClient, "export", path)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out)), &result), out)
	return result
}

// soak runs the scenarios in phases over total, so that each shows on the
// dashboard: errors, long traces, heavy traces, floods, one huge trace, and a
// quiet end. The baseline keeps running throughout.
func soak(t *testing.T, g *deps.Telemetrygen, total time.Duration) {
	t.Helper()
	start := time.Now()
	phase := func(fraction float64, what string, run func()) {
		if wait := time.Until(start.Add(time.Duration(float64(total) * fraction))); wait > 0 {
			time.Sleep(wait)
		}
		t.Logf("%s  [+%2dm]  %s", time.Now().Format("15:04:05"), int(time.Since(start).Minutes()), what)
		run()
	}
	run := func(s deps.Scenario) func() {
		return func() { require.NoError(t, g.Run(s)) }
	}

	phase(0, "baseline: three services, no failures", func() {})
	phase(1.0/6, "errors: traces that all fail", run(deps.Errors(total/12)))
	phase(1.0/3, "long traces: three traces of 6 hours", func() {
		for range 3 {
			run(deps.LongTrace(30 * time.Minute))()
		}
	})
	phase(1.0/2, "heavy: one trace of 100000 spans, and verbose spans", func() {
		run(deps.ManySpans(100000))()
		run(deps.VerboseSpans(total / 20))()
	})
	phase(2.0/3, "flood: three bursts of traffic", func() {
		for i := range 3 {
			run(deps.Flood(30 * time.Second))()
			if i < 2 {
				time.Sleep(total / 36)
			}
		}
	})
	phase(3.0/4, "huge trace: one trace of about 100 MB", run(deps.HugeTrace(100)))
	phase(5.0/6, "recovery: only the baseline", func() {})
	phase(1, "done: the data stays", func() {})
	require.NoError(t, g.WaitForScenarios(10*time.Minute))
}
