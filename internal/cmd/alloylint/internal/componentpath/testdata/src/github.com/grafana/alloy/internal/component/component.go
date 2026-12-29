// Package component is a stub of the real internal/component package. The
// analyzer recognizes component.Register by this import path, so the fake
// component packages in testdata import this stub instead.
package component

type Registration struct {
	Name string
}

func Register(Registration) {}
