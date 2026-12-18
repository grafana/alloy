package deps

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/grafana/alloy/integration-tests/k8s/harness"
	"github.com/grafana/alloy/integration-tests/k8s/util"
)

const (
	// Both must match manifests/mimir.yaml.
	mimirSelector = "app=mimir"
	mimirHTTPPort = "9009"
)

//go:embed manifests/mimir.yaml
var mimirManifest string

type metricsResponse struct {
	Status string `json:"status"`
	Data   []struct {
		Name string `json:"__name__"`
	} `json:"data"`
}

type metadataResponse struct {
	Status string                      `json:"status"`
	Data   map[string][]MetricMetadata `json:"data"`
}

type instantQueryResponse struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Metric    map[string]string `json:"metric"`
			Value     []any             `json:"value"`
			Histogram []any             `json:"histogram"`
		} `json:"result"`
	} `json:"data"`
}

type rangeVectorQueryResponse struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Values [][]any           `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

type seriesResponse struct {
	Status string              `json:"status"`
	Data   []map[string]string `json:"data"`
}

// MetricMetadata is one metadata entry from Mimir's metadata endpoint. As the
// input to AssertMetadata, empty fields are not asserted.
type MetricMetadata struct {
	Type string `json:"type"`
	Help string `json:"help"`
	Unit string `json:"unit"`
}

// Mimir runs a single-pod Mimir in monolithic mode (filesystem storage,
// in-memory rings). In-cluster URL: http://mimir:9009.
type Mimir struct {
	opts            MimirOptions
	namespace       string
	localPort       string
	stopPortForward func()
	installed       bool
}

type MimirOptions struct {
	Namespace string
}

func NewMimir(opts MimirOptions) *Mimir {
	return &Mimir{opts: opts, namespace: opts.Namespace}
}

func (m *Mimir) Name() string { return "mimir" }

func (m *Mimir) Install(ctx *harness.TestContext) error {
	if m.namespace == "" {
		return fmt.Errorf("mimir namespace is required")
	}

	m.installed = true
	if err := util.Step("apply mimir manifest", func() error {
		return harness.ApplyManifest(m.namespace, mimirManifest)
	}); err != nil {
		return err
	}

	if err := util.Step("wait for mimir pod ready", func() error {
		return harness.WaitForReady(m.namespace, mimirSelector)
	}); err != nil {
		return err
	}

	localPort, stop, err := startPortForwardWithRetries(m.namespace, "mimir", 5, mimirHTTPPort)
	if err != nil {
		return err
	}
	m.localPort = localPort
	m.stopPortForward = stop
	return nil
}

func (m *Mimir) Cleanup() {
	if m.stopPortForward != nil {
		m.stopPortForward()
	}
	if !m.installed || m.namespace == "" {
		return
	}
	_ = harness.DeleteManifest(m.namespace, mimirManifest)
}

// labelMatchers returns the PromQL matchers selecting testName's series that
// also carry every label in matchLabels, in sorted order. Values are quoted so
// a quote or backslash in them cannot break the query.
func labelMatchers(testName string, matchLabels map[string]string) string {
	matchers := testNameLabel + "=" + strconv.Quote(testName)
	for _, name := range slices.Sorted(maps.Keys(matchLabels)) {
		matchers += "," + name + "=" + strconv.Quote(matchLabels[name])
	}
	return matchers
}

// AssertMetricNames polls Mimir for series labelled with
// alloy_test_name=testName and asserts every expected metric name is present.
func (m *Mimir) AssertMetricNames(t *testing.T, testName string, expectedMetrics []string) {
	t.Helper()
	m.AssertMetricNamesWithLabels(t, testName, expectedMetrics, nil)
}

// AssertMetricNamesWithLabels behaves like AssertMetricNames, but additionally
// requires the matched series to carry every label in matchLabels. Use it to
// assert that a label was applied to the target, not just that the metric
// arrived.
func (m *Mimir) AssertMetricNamesWithLabels(t *testing.T, testName string, expectedMetrics []string, matchLabels map[string]string) {
	t.Helper()
	mimirURL := m.endpoint("/prometheus/api/v1/")

	selector := labelMatchers(testName, matchLabels)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		queryURL, err := url.Parse(mimirURL + "series")
		require.NoError(c, err)
		values := queryURL.Query()
		values.Add("match[]", "{"+selector+"}")
		queryURL.RawQuery = values.Encode()
		resp := curl(c, queryURL.String(), nil)

		var parsed metricsResponse
		err = json.Unmarshal([]byte(resp), &parsed)
		require.NoError(c, err, "failed to parse mimir response: %s", resp)
		require.Equal(c, "success", parsed.Status, "mimir query failed: %s", resp)

		actualMetrics := make(map[string]struct{}, len(parsed.Data))
		for _, metric := range parsed.Data {
			actualMetrics[metric.Name] = struct{}{}
		}

		var missingMetrics []string
		for _, expectedMetric := range expectedMetrics {
			if _, exists := actualMetrics[expectedMetric]; !exists {
				missingMetrics = append(missingMetrics, expectedMetric)
			}
		}

		require.Emptyf(c, missingMetrics, "missing expected metrics for {%s}: %v found=%v", selector, missingMetrics, actualMetrics)
	}, timeout, retryInterval)
}

// AssertNoSeries queries Mimir for series matching metricName (scoped to
// testName and matchLabels) and asserts there are none. Call it after
// AssertMetricNames has proved the same target reports other series, otherwise
// it passes before any data has arrived.
func (m *Mimir) AssertNoSeries(t *testing.T, testName, metricName string, matchLabels map[string]string) {
	t.Helper()

	selector := metricName + "{" + labelMatchers(testName, matchLabels) + "}"

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		queryURL, err := url.Parse(m.endpoint("/prometheus/api/v1/series"))
		require.NoError(c, err)
		values := queryURL.Query()
		values.Add("match[]", selector)
		queryURL.RawQuery = values.Encode()
		resp := curl(c, queryURL.String(), nil)

		var parsed seriesResponse
		require.NoError(c, json.Unmarshal([]byte(resp), &parsed), "failed to parse series response: %s", resp)
		require.Equal(c, "success", parsed.Status, "mimir series query failed: %s", resp)
		require.Emptyf(c, parsed.Data, "expected no series for %s", selector)
	}, timeout, retryInterval)
}

// Sample is one float sample returned by an instant query.
type Sample struct {
	Labels map[string]string
	Value  float64
}

// AssertSamples polls an instant query for each metric (scoped to testName)
// and asserts it returns float samples. It then calls assertSamples with every
// sample of the metric so callers decide what to check. Assertions are
// retried, so use the supplied CollectT rather than t.
func (m *Mimir) AssertSamples(t *testing.T, testName string, metrics []string, assertSamples func(c *assert.CollectT, metric string, samples []Sample)) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		for _, metric := range metrics {
			samples := m.QuerySamples(c, metric+"{"+labelMatchers(testName, nil)+"}")
			require.NotEmptyf(c, samples, "%s: no samples for %s=%s", metric, testNameLabel, testName)
			assertSamples(c, metric, samples)
		}
	}, timeout, retryInterval)
}

// QuerySamples runs a PromQL instant query once and returns its float
// samples. It does not retry: call it inside require.EventuallyWithT.
func (m *Mimir) QuerySamples(c *assert.CollectT, query string) []Sample {
	queryURL, err := url.Parse(m.endpoint("/prometheus/api/v1/query"))
	require.NoError(c, err)
	values := queryURL.Query()
	values.Set("query", query)
	queryURL.RawQuery = values.Encode()
	resp := curl(c, queryURL.String(), nil)

	var parsed instantQueryResponse
	require.NoError(c, json.Unmarshal([]byte(resp), &parsed), "failed to parse query response: %s", resp)
	require.Equal(c, "success", parsed.Status, "mimir query failed: %s", resp)

	samples := make([]Sample, 0, len(parsed.Data.Result))
	for _, result := range parsed.Data.Result {
		require.Lenf(c, result.Value, 2, "%s: expected a float sample, got %v", query, result.Value)
		text, ok := result.Value[1].(string)
		require.Truef(c, ok, "%s: unexpected sample value %v", query, result.Value[1])
		value, convErr := strconv.ParseFloat(text, 64)
		require.NoErrorf(c, convErr, "%s: %v", query, convErr)
		samples = append(samples, Sample{Labels: result.Metric, Value: value})
	}
	return samples
}

// AssertSamplesPositive asserts each metric (scoped to testName) has at least
// one sample greater than zero. It checks a metric is not just present but
// reports real data.
func (m *Mimir) AssertSamplesPositive(t *testing.T, testName string, metrics []string) {
	t.Helper()
	m.AssertSamples(t, testName, metrics, func(c *assert.CollectT, metric string, samples []Sample) {
		assert.Truef(c, slices.ContainsFunc(samples, func(s Sample) bool { return s.Value > 0 }), "%s: expected a positive sample, got %v", metric, samples)
	})
}

// AssertSampleTimestamps polls an instant query for the raw samples of metric
// (scoped to testName and matchLabels) over window, for example "1m". It calls
// assertSeries with the sample timestamps, in seconds, of each returned series.
// Assertions are retried, so use the supplied CollectT rather than t.
func (m *Mimir) AssertSampleTimestamps(t *testing.T, testName, metric, window string, matchLabels map[string]string, assertSeries func(c *assert.CollectT, labels map[string]string, timestamps []float64)) {
	t.Helper()
	base := m.endpoint("/prometheus/api/v1/query")

	selector := labelMatchers(testName, matchLabels)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		queryURL, err := url.Parse(base)
		require.NoError(c, err)
		values := queryURL.Query()
		values.Set("query", metric+"{"+selector+"}["+window+"]")
		queryURL.RawQuery = values.Encode()
		resp := curl(c, queryURL.String(), nil)

		var parsed rangeVectorQueryResponse
		require.NoError(c, json.Unmarshal([]byte(resp), &parsed), "failed to parse query response: %s", resp)
		require.Equal(c, "success", parsed.Status, "mimir query failed: %s", resp)
		require.NotEmptyf(c, parsed.Data.Result, "%s: no samples for {%s}", metric, selector)

		for _, result := range parsed.Data.Result {
			timestamps := make([]float64, 0, len(result.Values))
			for _, sample := range result.Values {
				require.Lenf(c, sample, 2, "%s: unexpected sample shape %v", metric, sample)
				ts, ok := sample[0].(float64)
				require.Truef(c, ok, "%s: unexpected timestamp %v", metric, sample[0])
				timestamps = append(timestamps, ts)
			}
			assertSeries(c, result.Metric, timestamps)
		}
	}, timeout, retryInterval)
}

// HistogramSample is one native histogram sample returned by an instant query.
type HistogramSample struct {
	Labels  map[string]string
	Count   float64
	Sum     float64
	Buckets []HistogramBucket
}

// Name returns the sample's metric name.
func (h HistogramSample) Name() string { return h.Labels["__name__"] }

// HistogramBucket is one bucket of a native histogram. BoundaryRule follows
// Prometheus' encoding: 0 open both ends, 1 closed left, 2 closed right,
// 3 closed both ends.
type HistogramBucket struct {
	BoundaryRule int
	Lower        float64
	Upper        float64
	Count        float64
}

// AssertHistograms polls an instant query for each metric (scoped to testName)
// and asserts it arrives as a native histogram rather than a float sample. It
// then calls assertSample for every returned sample so callers decide what to
// check. Assertions are retried, so use the supplied CollectT rather than t.
func (m *Mimir) AssertHistograms(t *testing.T, testName string, metrics []string, assertSample func(c *assert.CollectT, sample HistogramSample)) {
	t.Helper()
	base := m.endpoint("/prometheus/api/v1/query")

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		for _, metric := range metrics {
			queryURL, err := url.Parse(base)
			require.NoError(c, err)
			values := queryURL.Query()
			values.Set("query", metric+"{"+labelMatchers(testName, nil)+"}")
			queryURL.RawQuery = values.Encode()
			resp := curl(c, queryURL.String(), nil)

			var parsed instantQueryResponse
			require.NoError(c, json.Unmarshal([]byte(resp), &parsed), "failed to parse query response: %s", resp)
			require.Equal(c, "success", parsed.Status, "mimir query failed: %s", resp)
			require.NotEmptyf(c, parsed.Data.Result, "%s: no samples for %s=%s", metric, testNameLabel, testName)

			for _, result := range parsed.Data.Result {
				require.Emptyf(c, result.Value, "%s: expected a native histogram, got a float sample", metric)
				sample, convErr := toHistogramSample(result.Metric, result.Histogram)
				require.NoErrorf(c, convErr, "%s: %v", metric, convErr)
				assertSample(c, sample)
			}
		}
	}, timeout, retryInterval)
}

func toHistogramSample(labels map[string]string, raw []any) (HistogramSample, error) {
	if len(raw) != 2 {
		return HistogramSample{}, fmt.Errorf("expected a native histogram sample, got %d fields", len(raw))
	}
	data, ok := raw[1].(map[string]any)
	if !ok {
		return HistogramSample{}, fmt.Errorf("unexpected histogram shape %T", raw[1])
	}

	sample := HistogramSample{Labels: labels}
	var err error
	if sample.Count, err = numericField(data, "count"); err != nil {
		return HistogramSample{}, err
	}
	if sample.Sum, err = numericField(data, "sum"); err != nil {
		return HistogramSample{}, err
	}

	buckets, _ := data["buckets"].([]any)
	for i, rawBucket := range buckets {
		fields, isSlice := rawBucket.([]any)
		if !isSlice || len(fields) != 4 {
			return HistogramSample{}, fmt.Errorf("bucket %d: expected 4 fields, got %v", i, rawBucket)
		}
		bucket := HistogramBucket{}
		for j, target := range []*float64{nil, &bucket.Lower, &bucket.Upper, &bucket.Count} {
			if j == 0 {
				rule, isNumber := fields[0].(float64)
				if !isNumber {
					return HistogramSample{}, fmt.Errorf("bucket %d: boundary rule is %T", i, fields[0])
				}
				bucket.BoundaryRule = int(rule)
				continue
			}
			text, isString := fields[j].(string)
			if !isString {
				return HistogramSample{}, fmt.Errorf("bucket %d field %d: expected a string, got %T", i, j, fields[j])
			}
			if *target, err = strconv.ParseFloat(text, 64); err != nil {
				return HistogramSample{}, fmt.Errorf("bucket %d field %d: %w", i, j, err)
			}
		}
		sample.Buckets = append(sample.Buckets, bucket)
	}

	return sample, nil
}

func numericField(data map[string]any, field string) (float64, error) {
	text, ok := data[field].(string)
	if !ok {
		return 0, fmt.Errorf("missing histogram %s", field)
	}
	return strconv.ParseFloat(text, 64)
}

// AssertMetricWithLabels asserts that metricName has at least one series
// for testName carrying every given label with a non-empty value. Passing
// multiple labels requires them on the same series. Naming the metric confirms
// the labels are attached to a real cAdvisor metric, not just any series.
func (m *Mimir) AssertMetricWithLabels(t *testing.T, testName, metricName string, labelNames ...string) {
	t.Helper()

	matchers := labelMatchers(testName, nil)
	for _, labelName := range labelNames {
		matchers += "," + labelName + "=~\".+\""
	}
	selector := metricName + "{" + matchers + "}"

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		queryURL, err := url.Parse(m.endpoint("/prometheus/api/v1/series"))
		require.NoError(c, err)
		values := queryURL.Query()
		values.Add("match[]", selector)
		queryURL.RawQuery = values.Encode()
		resp := curl(c, queryURL.String(), nil)

		var parsed seriesResponse
		require.NoError(c, json.Unmarshal([]byte(resp), &parsed), "failed to parse series response: %s", resp)
		require.Equal(c, "success", parsed.Status, "mimir series query failed: %s", resp)
		require.NotEmptyf(c, parsed.Data, "no %s series carrying labels %v for %s=%s", metricName, labelNames, testNameLabel, testName)
	}, timeout, retryInterval)
}

// AssertMetadataFunc polls Mimir's /api/v1/metadata and calls assertMetadata
// with the entries of every metric. Assertions are retried, so use the supplied
// CollectT rather than t.
func (m *Mimir) AssertMetadataFunc(t *testing.T, assertMetadata func(c *assert.CollectT, metadata map[string][]MetricMetadata)) {
	t.Helper()
	endpoint := m.endpoint("/prometheus/api/v1/metadata")

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		resp := curl(c, endpoint, nil)

		var parsed metadataResponse
		err := json.Unmarshal([]byte(resp), &parsed)
		require.NoError(c, err, "failed to parse mimir metadata response: %s", resp)
		require.Equal(c, "success", parsed.Status, "mimir metadata query failed: %s", resp)

		assertMetadata(c, parsed.Data)
	}, timeout, retryInterval)
}

// AssertMetadata asserts each expected metric has exactly one metadata entry
// with the requested Type, Help and Unit.
func (m *Mimir) AssertMetadata(t *testing.T, expected map[string]MetricMetadata) {
	t.Helper()
	m.AssertMetadataFunc(t, func(c *assert.CollectT, metadata map[string][]MetricMetadata) {
		var missing []string
		var mismatched []string
		for name, want := range expected {
			entries, ok := metadata[name]
			if !ok || len(entries) == 0 {
				missing = append(missing, name)
				continue
			}
			if len(entries) != 1 {
				mismatched = append(mismatched, fmt.Sprintf("%s: want exactly 1 metadata entry, got %d", name, len(entries)))
				continue
			}
			got := entries[0]
			if want.Type != "" && got.Type != want.Type {
				mismatched = append(mismatched, fmt.Sprintf("%s: type want=%q got=%q", name, want.Type, got.Type))
			}
			if want.Help != "" && got.Help != want.Help {
				mismatched = append(mismatched, fmt.Sprintf("%s: help want=%q got=%q", name, want.Help, got.Help))
			}
			if want.Unit != "" && got.Unit != want.Unit {
				mismatched = append(mismatched, fmt.Sprintf("%s: unit want=%q got=%q", name, want.Unit, got.Unit))
			}
		}

		require.Emptyf(c, missing, "missing metadata for metrics: %v", missing)
		require.Emptyf(c, mismatched, "metadata mismatches: %v", mismatched)
	})
}

func (m *Mimir) CheckAlertsConfig(t *testing.T, expectedFile string) {
	t.Helper()
	expectedMimirConfigBytes, err := os.ReadFile(expectedFile)
	require.NoError(t, err)
	expectedMimirConfig := string(expectedMimirConfigBytes)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		actualMimirConfig := curl(c, m.endpoint("/api/v1/alerts"), nil)
		require.Equal(c, expectedMimirConfig, actualMimirConfig)
	}, timeout, retryInterval)
}

// RuleGroup is the part of a rule group in Mimir's ruler API that tests assert on.
type RuleGroup struct {
	Name  string `yaml:"name"`
	Rules []Rule `yaml:"rules"`
}

// Rule is a recording or alerting rule in a RuleGroup.
type Rule struct {
	Record string `yaml:"record"`
	Alert  string `yaml:"alert"`
	Expr   string `yaml:"expr"`
}

// QueryRules polls Mimir's ruler API for all rule groups and calls assertRules
// with them, indexed by Mimir namespace. The listing must be valid YAML, as
// Alloy reads the same listing to sync rules. Assertions are retried, so use
// the supplied CollectT rather than t.
func (m *Mimir) QueryRules(t *testing.T, assertRules func(c *assert.CollectT, rules map[string][]RuleGroup)) {
	t.Helper()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		resp := curl(c, m.endpoint("/prometheus/config/v1/rules"), nil)

		var parsed map[string][]RuleGroup
		require.NoError(c, yaml.Unmarshal([]byte(resp), &parsed), "failed to parse mimir rules response: %s", resp)
		assertRules(c, parsed)
	}, timeout, retryInterval)
}

func (m *Mimir) endpoint(path string) string {
	return "http://localhost:" + m.localPort + path
}
