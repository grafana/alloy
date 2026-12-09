package deps

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/integration-tests/internal/lokihttp"
	"github.com/grafana/alloy/integration-tests/k8s/harness"
	"github.com/grafana/alloy/integration-tests/k8s/util"
)

const (
	// Both must match manifests/loki.yaml.
	lokiSelector = "app=loki"
	lokiHTTPPort = "3100"

	// lokiQueryLimit caps how many entries Loki returns per query.
	// High enough to cover any realistic test.
	lokiQueryLimit = 1000

	lokiImage = "grafana/loki:3.5.5"
)

//go:embed manifests/loki.yaml
var lokiManifest string

// Compile-time check that *Loki satisfies the harness.Dependency interface.
var _ harness.Dependency = (*Loki)(nil)

// Loki runs a single-pod Loki in monolithic mode (filesystem storage,
// in-memory rings). In-cluster URL: http://loki:3100.
type Loki struct {
	opts            LokiOptions
	namespace       string
	localPort       string
	stopPortForward func()
	installed       bool
}

type LokiOptions struct {
	Namespace string
}

func NewLoki(opts LokiOptions) *Loki {
	return &Loki{opts: opts, namespace: opts.Namespace}
}

func (l *Loki) Name() string { return "loki" }

func (l *Loki) Install(ctx *harness.TestContext) error {
	if l.namespace == "" {
		return errors.New("loki namespace is required")
	}

	if err := ensureKindImage(lokiImage); err != nil {
		return fmt.Errorf("faild to load loki image: %w", err)
	}

	l.installed = true
	if err := util.Step("apply loki manifest", func() error {
		return harness.ApplyManifest(l.namespace, lokiManifest)
	}); err != nil {
		return err
	}

	if err := util.Step("wait for loki pod ready", func() error {
		return harness.WaitForReady(l.namespace, lokiSelector)
	}); err != nil {
		return err
	}

	localPort, stop, err := startPortForwardWithRetries(l.namespace, "loki", 5, lokiHTTPPort)
	if err != nil {
		return err
	}
	l.localPort = localPort
	l.stopPortForward = stop
	return nil
}

func (l *Loki) Cleanup() {
	if l.stopPortForward != nil {
		l.stopPortForward()
	}
	if !l.installed || l.namespace == "" {
		return
	}
	_ = harness.DeleteManifest(l.namespace, lokiManifest)
}

func (l *Loki) endpoint(path string) string {
	return "http://localhost:" + l.localPort + path
}

// LogMatcher selects entries by stream labels and structured metadata. Both are
// treated as subsets of the entry's own.
type LogMatcher struct {
	Labels             map[string]string
	StructuredMetadata map[string]string
}

// ExpectedLogResult is the per-assertion shape used by AssertLogCounts. An
// entry matches when its stream labels are a superset of Labels and its
// structured metadata is a superset of StructuredMetadata.
type ExpectedLogResult struct {
	EntryCount         int
	Labels             map[string]string
	StructuredMetadata map[string]string
}

// AssertLogs polls Loki for the entries of testName selected by m and calls
// assertEntries with them, so callers decide what to check. Assertions are
// retried, so use the supplied CollectT rather than t.
//
// The matcher's Labels go into the LogQL selector, so it is unaffected by
// unrelated entries pushing it past the query limit. StructuredMetadata is
// matched on the returned entries.
func (l *Loki) AssertLogs(t *testing.T, testName string, m LogMatcher, assertEntries func(c *assert.CollectT, entries []lokihttp.LogEntry)) {
	t.Helper()
	l.assertLogs(t, testName, logCheck{matcher: m, assertEntries: assertEntries})
}

// AssertLogCounts asserts that exactly EntryCount entries of testName match
// each ExpectedLogResult.
func (l *Loki) AssertLogCounts(t *testing.T, testName string, expected ...ExpectedLogResult) {
	t.Helper()
	checks := make([]logCheck, 0, len(expected))
	for _, e := range expected {
		checks = append(checks, logCheck{
			matcher: LogMatcher{Labels: e.Labels, StructuredMetadata: e.StructuredMetadata},
			assertEntries: func(c *assert.CollectT, entries []lokihttp.LogEntry) {
				assert.Lenf(c, entries, e.EntryCount, "unexpected entry count for labels %v and structured metadata %v", e.Labels, e.StructuredMetadata)
			},
		})
	}
	l.assertLogs(t, testName, checks...)
}

// AssertLogsPresent asserts at least one entry of testName matches each
// matcher. Use it instead of AssertLogCounts when the number of entries is not
// deterministic.
func (l *Loki) AssertLogsPresent(t *testing.T, testName string, matchers ...LogMatcher) {
	t.Helper()
	checks := make([]logCheck, 0, len(matchers))
	for _, m := range matchers {
		checks = append(checks, logCheck{
			matcher: m,
			assertEntries: func(c *assert.CollectT, entries []lokihttp.LogEntry) {
				assert.NotEmptyf(c, entries, "no entries for labels %v and structured metadata %v", m.Labels, m.StructuredMetadata)
			},
		})
	}
	l.assertLogs(t, testName, checks...)
}

type logCheck struct {
	matcher       LogMatcher
	assertEntries func(c *assert.CollectT, entries []lokihttp.LogEntry)
}

// assertLogs runs every check in one retry loop, so all of them must pass on
// the same poll.
func (l *Loki) assertLogs(t *testing.T, testName string, checks ...logCheck) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		for _, check := range checks {
			check.assertEntries(c, l.queryEntries(c, testName, check.matcher))
		}
	}, timeout, retryInterval)
}

// AssertLabelsNotIndexed asserts that no series labelled
// alloy_test_name=<testName> has any of labels as an index label. Call it
// after AssertLogCounts, as it only checks series Loki already has.
func (l *Loki) AssertLabelsNotIndexed(t *testing.T, testName string, labels ...string) {
	t.Helper()

	seriesURL, err := url.Parse(l.endpoint("/loki/api/v1/series"))
	require.NoError(t, err)
	values := seriesURL.Query()
	values.Set("match[]", "{"+testNameLabel+"="+strconv.Quote(testName)+"}")
	seriesURL.RawQuery = values.Encode()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		resp := curl(c, seriesURL.String(), nil)

		var parsed lokihttp.LogSeriesResponse
		require.NoError(c, json.Unmarshal([]byte(resp), &parsed), "failed to parse loki response")
		require.Equal(c, "success", parsed.Status, "loki query failed: %s", parsed.Status)
		require.NotEmpty(c, parsed.Data, "no Loki series found for test %q", testName)

		for _, series := range parsed.Data {
			for _, label := range labels {
				assert.NotContainsf(c, series, label, "label %q was unexpectedly indexed in series %v", label, series)
			}
		}
	}, timeout, retryInterval)
}

func (l *Loki) queryEntries(c *assert.CollectT, testName string, m LogMatcher) []lokihttp.LogEntry {
	selectors := []string{testNameLabel + "=" + strconv.Quote(testName)}
	for name, value := range m.Labels {
		selectors = append(selectors, name+"="+strconv.Quote(value))
	}
	sort.Strings(selectors)

	queryURL, err := url.Parse(l.endpoint("/loki/api/v1/query_range"))
	require.NoError(c, err)
	values := queryURL.Query()
	values.Set("query", "{"+strings.Join(selectors, ",")+"}")
	values.Set("limit", strconv.Itoa(lokiQueryLimit))
	queryURL.RawQuery = values.Encode()

	resp := curl(c, queryURL.String(), http.Header{
		"X-Loki-Response-Encoding-Flags": []string{"categorize-labels"},
	})

	var parsed lokihttp.LogResponse
	require.NoError(c, json.Unmarshal([]byte(resp), &parsed), "failed to parse loki response")
	require.Equal(c, "success", parsed.Status, "loki query failed: %s", parsed.Status)

	// Labels are already enforced by the selector.
	return matchingEntries(m.StructuredMetadata, parsed.Data.Result)
}

// matchingEntries returns all entries whose structured metadata is a superset
// of metadata.
func matchingEntries(metadata map[string]string, result []lokihttp.LogData) []lokihttp.LogEntry {
	var entries []lokihttp.LogEntry
	for _, r := range result {
		for _, v := range r.Values {
			if mapContains(v.Metadata.StructuredMetadata, metadata) {
				entries = append(entries, v)
			}
		}
	}
	return entries
}

func mapContains(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}
