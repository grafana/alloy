package scrape

import "github.com/grafana/alloy/internal/component"

// Reported: name is a var, so its value is only known at runtime.
var name = "prometheus.scrape"

func init() {
	component.Register(component.Registration{Name: name}) // want `component name must be a constant string`
}
