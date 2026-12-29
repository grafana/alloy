package process

import "github.com/grafana/alloy/internal/component"

// Not reported: the name is a constant expression, which the compiler
// evaluates to "loki.process", matching this package.
const name = "loki." + "process"

func init() {
	component.Register(component.Registration{Name: name})
}
