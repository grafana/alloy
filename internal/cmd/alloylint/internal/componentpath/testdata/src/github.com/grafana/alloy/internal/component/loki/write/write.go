package write

import "github.com/grafana/alloy/internal/component"

// Not reported: the name matches this package.
func init() {
	component.Register(component.Registration{Name: "loki.write"})
}
