package stages

import (
	"encoding"
	"errors"
	"fmt"

	"github.com/jmespath-community/go-jmespath"

	"github.com/grafana/alloy/syntax"
)

// Source names a value in the extracted map for stages that read their input
// from it. Unlike SourceType below (which selects the kind of location a
// stage reads from), a Source is the non-empty key itself; rejecting the
// empty string at decode time keeps misconfigurations out of the pipeline.
type Source string

var (
	_ encoding.TextMarshaler   = Source("")
	_ encoding.TextUnmarshaler = (*Source)(nil)
)

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *Source) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		return errors.New("source cannot be empty")
	}
	*s = Source(text)
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (s Source) MarshalText() (text []byte, err error) {
	return []byte(s), nil
}

type SourceType string

const (
	SourceTypeLine               SourceType = "line"
	SourceTypeLabel              SourceType = "label"
	SourceTypeStructuredMetadata SourceType = "structured_metadata"
	SourceTypeExtractedMap       SourceType = "extracted"
)

var (
	_ encoding.TextMarshaler   = SourceType("")
	_ encoding.TextUnmarshaler = (*SourceType)(nil)
)

// UnmarshalText implements encoding.TextUnmarshaler.
func (t *SourceType) UnmarshalText(text []byte) error {
	str := string(text)
	switch str {
	case string(SourceTypeLine), string(SourceTypeLabel), string(SourceTypeStructuredMetadata), string(SourceTypeExtractedMap):
		*t = SourceType(str)
	default:
		return fmt.Errorf("unknown source_type: %s", str)
	}

	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (t SourceType) MarshalText() (text []byte, err error) {
	return []byte(t), nil
}

var _ syntax.Unmarshaler = (*JMESExpressions)(nil)

// JMESExpressions maps names to JMESPath expressions. An empty expression
// uses the name as the expression.
type JMESExpressions map[string]string

func (e *JMESExpressions) UnmarshalAlloy(f func(any) error) error {
	var raw map[string]string
	if err := f(&raw); err != nil {
		return err
	}
	exprs := JMESExpressions(raw)
	if _, err := exprs.compile(); err != nil {
		return err
	}
	*e = exprs
	return nil
}

func (e JMESExpressions) compile() (map[string]jmespath.JMESPath, error) {
	compiled := make(map[string]jmespath.JMESPath, len(e))
	for name, expr := range e {
		if expr == "" {
			expr = name
		}
		jmes, err := jmespath.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("could not compile JMES expression: %w", err)
		}
		compiled[name] = jmes
	}
	return compiled, nil
}
