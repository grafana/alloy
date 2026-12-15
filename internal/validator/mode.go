package validator

import "fmt"

// Mode controls how much of the configuration Validate checks.
type Mode string

const (
	// ModeFull checks syntax and the whole component graph. It is the default.
	ModeFull Mode = "full"
	// ModeSyntax only checks that the sources can be parsed. Nothing that
	// requires other sources, such as references between components, is checked.
	ModeSyntax Mode = "syntax"
)

// String implements the pflag.Value interface.
func (m Mode) String() string {
	if m == "" {
		return string(ModeFull)
	}
	return string(m)
}

// Set implements the pflag.Value interface.
func (m *Mode) Set(s string) error {
	switch Mode(s) {
	case ModeFull, ModeSyntax:
		*m = Mode(s)
		return nil
	}
	return fmt.Errorf("invalid mode %q, supported values: %q, %q", s, ModeFull, ModeSyntax)
}

// Type implements the pflag.Value interface. This value is displayed as a placeholder in help messages.
func (m Mode) Type() string {
	return "<mode>"
}
