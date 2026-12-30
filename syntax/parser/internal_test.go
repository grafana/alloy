package parser

import (
	"testing"

	"github.com/grafana/alloy/syntax/ast"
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

func TestObjectFieldNameSourceEndPos(t *testing.T) {
	tt := []struct {
		name    string
		input   string
		wantEnd int
	}{
		{name: "identifier", input: `field_a = 5`, wantEnd: 6},
		{name: "quoted", input: `"field_a" = 5`, wantEnd: 8},
		{name: "escaped quote", input: `"a\"b" = 1`, wantEnd: 5},
		{name: "tab escape", input: `"tab\there" = 2`, wantEnd: 10},
		{name: "unicode escape", input: `"\u00e9" = 3`, wantEnd: 7},
		{name: "empty", input: `"" = 4`, wantEnd: 1},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			p := newParser(t.Name(), []byte(tc.input))

			res := p.parseField()

			end := ast.EndPos(res.Name).Offset()
			assert.Equal(t, tc.wantEnd, end)
			assert.GreaterOrEqual(t, end, ast.StartPos(res.Name).Offset())
		})
	}
}
