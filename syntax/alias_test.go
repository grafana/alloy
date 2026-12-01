package syntax_test

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

// aliasedUpstream stands in for an upstream struct whose names differ from
// the names Alloy has always used.
type aliasedUpstream struct {
	PassThrough aliasedPassThrough `mapstructure:"pass_through"`
	MaxItems    int                `mapstructure:"max_items"`
}

type aliasedPassThrough struct {
	Gauge bool `mapstructure:"gauge"`
}

func init() {
	syntax.RegisterAlloyName[aliasedUpstream]("pass_through", "passthrough")
	syntax.RegisterAlloyName[aliasedUpstream]("max_items", "limit")
}

func TestAlloyName(t *testing.T) {
	expect := aliasedUpstream{PassThrough: aliasedPassThrough{Gauge: true}, MaxItems: 5}

	t.Run("Alloy names", func(t *testing.T) {
		var actual aliasedUpstream
		require.NoError(t, syntax.Unmarshal([]byte(`
			passthrough { gauge = true }
			limit = 5
		`), &actual))
		require.Equal(t, expect, actual)
	})

	t.Run("upstream names", func(t *testing.T) {
		var actual aliasedUpstream
		require.NoError(t, syntax.Unmarshal([]byte(`
			pass_through { gauge = true }
			max_items = 5
		`), &actual))
		require.Equal(t, expect, actual)
	})

	t.Run("both names for a block", func(t *testing.T) {
		err := syntax.Unmarshal([]byte(`
			passthrough  { gauge = true }
			pass_through { gauge = false }
		`), &aliasedUpstream{})
		require.ErrorContains(t, err, `"passthrough" and "pass_through" are two names for the same setting; use only one`)
	})

	t.Run("both names for an attribute", func(t *testing.T) {
		err := syntax.Unmarshal([]byte(`
			limit     = 1
			max_items = 2
		`), &aliasedUpstream{})
		require.ErrorContains(t, err, `"limit" and "max_items" are two names for the same setting; use only one`)
	})

	t.Run("Marshal prints the Alloy name", func(t *testing.T) {
		bb, err := syntax.Marshal(expect)
		require.NoError(t, err)
		require.Equal(t, "passthrough {\n\tgauge = true\n}\nlimit = 5", string(bb))
	})

	t.Run("AlloyNames", func(t *testing.T) {
		require.Equal(t,
			map[string]string{"pass_through": "passthrough", "max_items": "limit"},
			syntax.AlloyNames(reflect.TypeFor[aliasedUpstream]()))
	})
}
