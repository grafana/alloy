package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestObjectFieldName(t *testing.T) {
	tt := []struct {
		name  string
		input string
		want  string
	}{
		{name: "identifier", input: `field_a   = 5`, want: "field_a"},
		{name: "quoted", input: `"field_a" = 5`, want: "field_a"},
		{name: "escaped quote", input: `"a\"b" = 1`, want: `a"b`},
		{name: "tab escape", input: `"tab\there" = 2`, want: "tab\there"},
		{name: "unicode escape", input: `"\u00e9" = 3`, want: "é"},
		{name: "empty", input: `"" = 4`, want: ""},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			p := newParser(t.Name(), []byte(tc.input))

			res := p.parseField()

			assert.Equal(t, tc.want, res.Name.Name)
			assert.True(t, res.Quoted || tc.name == "identifier")
		})
	}
}
