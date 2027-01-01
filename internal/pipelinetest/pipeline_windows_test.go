package pipelinetest

import "testing"

// TestWindowsPipelines runs the tests that need Windows, such as tests of
// prometheus.exporter.windows.
func TestWindowsPipelines(t *testing.T) {
	runPipelineTests(t, "tests_windows")
}
