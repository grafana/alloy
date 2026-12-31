package write

import "github.com/grafana/alloy/internal/component"

// Not reported: _test.go files are skipped, because tests register
// throwaway components.
func init() {
	component.Register(component.Registration{Name: "test.only"})
}
