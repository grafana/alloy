package write

import "github.com/grafana/alloy/internal/component"

// Not reported: a component may be registered in several files of its
// package, like platform-specific files do.
func init() {
	component.Register(component.Registration{Name: "loki.write"})
}
