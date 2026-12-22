package componentpath_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/grafana/alloy/internal/cmd/alloylint/internal/componentpath"
)

// TestAnalyzer runs the analyzer on small fake packages and checks what it
// reports. It uses analysistest, the standard way to test Go analyzers.
//
// How it works:
//
//   - testdata/src is treated as a GOPATH. The import path
//     github.com/grafana/alloy/internal/component/loki/write is loaded from
//     testdata/src/github.com/grafana/alloy/internal/component/loki/write.
//   - testdata/src/github.com/grafana/alloy/internal/component/component.go
//     is a stub of the real internal/component package, with just Register.
//     The fake packages import it like real components do.
//   - The expected results live in the fake source files, not in this test.
//
// A line that must be reported ends with a want comment:
//
//	component.Register(...) // want `component name must be a constant string`
//
// The text between backticks is a regular expression that the report on
// that line must match. A line without a want comment must not be reported.
// The test fails on a missing or an unexpected report.
//
// To add a case:
//
//  1. Create a package under
//     testdata/src/github.com/grafana/alloy/internal/component, for example
//     loki/source/file/file.go, which calls component.Register in an init
//     function.
//  2. Add a // want comment to each line that must be reported. If nothing
//     should be reported, add a comment saying "Not reported: <why>".
//  3. Add the package to the list below, with a short note on what it checks.
//
// The fake packages are only loaded by this test; they aren't built with
// Alloy, because Go ignores directories named testdata.
func TestAnalyzer(t *testing.T) {
	const component = "github.com/grafana/alloy/internal/component/"
	analysistest.Run(t, analysistest.TestData(), componentpath.Analyzer,
		component+"loki/process",      // Name is a constant expression: not reported.
		component+"loki/write",        // Registered in two files, and once in a _test.go file: not reported.
		component+"discovery/aws",     // Registers discovery.aws and discovery.ec2: only discovery.ec2 is reported.
		component+"prometheus/scrape", // Name is a var: reported.
		component+"common",            // Registers nothing: not reported.
	)
}
