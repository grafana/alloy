package database_observability

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The library becomes its own module for OCB builds, so it can't depend on the
// root Alloy module or Loki.
func TestNoRootModuleDependencies(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "./...").CombinedOutput()
	require.NoError(t, err, string(out))

	var bad []string
	for _, pkg := range strings.Fields(string(out)) {
		switch {
		case pkg == "github.com/grafana/alloy/internal/lib/database_observability", strings.HasPrefix(pkg, "github.com/grafana/alloy/internal/lib/database_observability/"):
		case strings.HasPrefix(pkg, "github.com/grafana/alloy/"), strings.HasPrefix(pkg, "github.com/grafana/loki/"):
			bad = append(bad, pkg)
		}
	}
	require.Empty(t, bad, "dbo11y must not import the root Alloy module or Loki")
}
