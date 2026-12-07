package variable

import (
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax/alloytypes"
	"github.com/grafana/alloy/syntax/encoding/alloyjson"
)

type testCapsule struct{}

func (testCapsule) AlloyCapsule() {}

func newTestVariable(t *testing.T, kind Kind, typ string, isConst bool, seed ...any) (*Variable, *[]Exports) {
	t.Helper()

	var published []Exports
	v := newVariable("variable.test.v", kind, slog.New(slog.NewTextHandler(io.Discard, nil)), func(e Exports) {
		published = append(published, e)
	})
	require.NoError(t, v.configure(typ, isConst, seed))

	return v, &published
}

func TestVariable_List(t *testing.T) {
	type contribution struct {
		owner string
		order int
		value any
	}

	tests := []struct {
		name          string
		seed          []any
		contributions []contribution
		removed       []string
		want          []any
	}{
		{
			name: "an empty list is an empty array, not null",
			want: []any{},
		},
		{
			name:          "values are ordered by order and then by owner",
			contributions: []contribution{{"c", 0, "c"}, {"a", 1, "a"}, {"b", 0, "b"}, {"d", -1, "d"}},
			want:          []any{"d", "b", "c", "a"},
		},
		{
			name:          "the value of the variable comes first",
			seed:          []any{"seed"},
			contributions: []contribution{{"a", -5, "a"}},
			want:          []any{"seed", "a"},
		},
		{
			name:          "an owner appending again replaces what it appended",
			contributions: []contribution{{"a", 0, "old"}, {"a", 0, "new"}},
			want:          []any{"new"},
		},
		{
			name:          "removing takes the values back",
			contributions: []contribution{{"a", 0, "a"}, {"b", 0, "b"}},
			removed:       []string{"a", "unknown"},
			want:          []any{"b"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, published := newTestVariable(t, KindList, TypeAny, false, tt.seed...)

			for _, c := range tt.contributions {
				require.NoError(t, v.Append(c.owner, c.order, c.value))
			}
			for _, owner := range tt.removed {
				v.Remove(owner)
			}

			require.Equal(t, tt.want, (*published)[len(*published)-1].Value)
			require.Same(t, v, (*published)[len(*published)-1].Ref.Handle)
		})
	}
}

func TestVariable_Alias(t *testing.T) {
	v, published := newTestVariable(t, KindAlias, TypeAny, false)
	last := func() any { return (*published)[len(*published)-1].Value }

	require.Nil(t, last(), "an alias that was never set is null")

	require.NoError(t, v.Set("a", 0, "a"))
	require.Equal(t, "a", last())

	require.NoError(t, v.Set("b", 0, "b"))
	require.Equal(t, "b", last(), "the highest owner wins")

	require.NoError(t, v.Set("c", -1, "c"))
	require.Equal(t, "b", last(), "a lower order loses")

	v.Remove("b")
	require.Equal(t, "a", last())

	v.Remove("a")
	v.Remove("c")
	require.Nil(t, last())
}

func TestVariable_AliasStartsFromItsValue(t *testing.T) {
	v, published := newTestVariable(t, KindAlias, TypeAny, false, "default")
	last := func() any { return (*published)[len(*published)-1].Value }

	require.Equal(t, "default", last())

	require.NoError(t, v.Set("a", 0, "a"))
	require.Equal(t, "a", last())

	v.Remove("a")
	require.Equal(t, "default", last())
}

func TestVariable_WrongKind(t *testing.T) {
	list, _ := newTestVariable(t, KindList, TypeAny, false)
	alias, _ := newTestVariable(t, KindAlias, TypeAny, false)

	require.ErrorContains(t, list.Set("a", 0, 1), "a can't contribute to variable.test.v: it is a variable.list, use variable.append")
	require.ErrorContains(t, alias.Append("a", 0, 1), "a can't contribute to variable.test.v: it is a variable.alias, use variable.set")
}

func TestVariable_Const(t *testing.T) {
	list, published := newTestVariable(t, KindList, TypeAny, true, "seed")

	require.ErrorContains(t, list.Append("a", 0, "a"), "const")
	require.Equal(t, []any{"seed"}, (*published)[len(*published)-1].Value)

	alias, _ := newTestVariable(t, KindAlias, TypeAny, true, "seed")
	require.ErrorContains(t, alias.Set("a", 0, "a"), "const")
}

func TestVariable_Types(t *testing.T) {
	tests := []struct {
		typ     string
		valid   []any
		invalid []any
	}{
		{TypeAny, []any{"a", 1, nil, testCapsule{}}, nil},
		{TypeString, []any{"a"}, []any{1, true, nil, []any{}, testCapsule{}}},
		{TypeNumber, []any{1, 1.5, uint(2), int64(3)}, []any{"1", true}},
		{TypeBool, []any{true}, []any{"true", 1}},
		{TypeArray, []any{[]any{1}, []string{}}, []any{"a", map[string]any{}}},
		{TypeObject, []any{map[string]any{"a": 1}}, []any{[]any{}, "a"}},
		{TypeCapsule, []any{testCapsule{}, &testCapsule{}}, []any{"a", 1, map[string]any{}}},
	}

	for _, tt := range tests {
		t.Run(tt.typ, func(t *testing.T) {
			for _, value := range tt.valid {
				v, _ := newTestVariable(t, KindList, tt.typ, false)
				require.NoError(t, v.Append("a", 0, value), "%#v", value)
			}
			for _, value := range tt.invalid {
				v, _ := newTestVariable(t, KindList, tt.typ, false)
				require.ErrorContains(t, v.Append("a", 0, value), "expected a value of type "+tt.typ, "%#v", value)
			}
		})
	}
}

func TestVariable_Configure(t *testing.T) {
	t.Run("a type that the contributed values don't match is rejected", func(t *testing.T) {
		v, published := newTestVariable(t, KindList, TypeAny, false)
		require.NoError(t, v.Append("a", 0, "a"))

		require.ErrorContains(t, v.configure(TypeNumber, false, nil), "contributed by a no longer matches")

		// The variable keeps working with the settings it had.
		require.NoError(t, v.Append("b", 0, "b"))
		require.Equal(t, []any{"a", "b"}, (*published)[len(*published)-1].Value)
	})

	t.Run("an unknown type is rejected", func(t *testing.T) {
		v := newVariable("variable.test.v", KindList, slog.New(slog.NewTextHandler(io.Discard, nil)), func(Exports) {})
		require.ErrorContains(t, v.configure("nope", false, nil), `unknown type "nope"`)
	})

	t.Run("a value of the wrong type is rejected", func(t *testing.T) {
		v := newVariable("variable.test.v", KindList, slog.New(slog.NewTextHandler(io.Discard, nil)), func(Exports) {})
		require.ErrorContains(t, v.configure(TypeString, false, []any{1}), "expected a value of type string")
	})
}

func TestVariable_DoesNotPublishWhenNothingChanged(t *testing.T) {
	v, published := newTestVariable(t, KindList, TypeAny, false)
	require.Len(t, *published, 1)

	require.NoError(t, v.Append("a", 0, "a"))
	require.NoError(t, v.Append("a", 0, "a"))
	require.Len(t, *published, 2)

	v.Remove("unknown")
	require.Len(t, *published, 2)

	// A value with a function inside, like a receiver, is never equal to a copy
	// of itself in reflect.DeepEqual, but it must not be republished either.
	withFunc := &struct{ f func() }{f: func() {}}
	require.NoError(t, v.Append("b", 0, withFunc))
	require.NoError(t, v.Append("b", 0, withFunc))
	require.Len(t, *published, 3)
}

func TestVariable_DebugInfo(t *testing.T) {
	v, _ := newTestVariable(t, KindList, TypeString, true, "seed")
	require.Equal(t, DebugInfo{Kind: "list", Type: "string", Const: true, Initial: []any{"seed"}}, v.debugInfo())

	v, _ = newTestVariable(t, KindList, TypeAny, false)
	require.NoError(t, v.Append("module/b", 1, "b"))
	require.NoError(t, v.Append("module/a", 1, "a"))
	require.NoError(t, v.Append("module/c", 0, "c"))

	require.Equal(t, DebugInfo{
		Kind: "list",
		Type: "any",
		Contributions: []ContributionInfo{
			{Component: "module/c", Order: 0, Value: "c"},
			{Component: "module/a", Order: 1, Value: "a"},
			{Component: "module/b", Order: 1, Value: "b"},
		},
	}, v.debugInfo(), "contributions are in the order they apply")

	alias, _ := newTestVariable(t, KindAlias, TypeAny, false, "default")
	require.Equal(t, "default", alias.debugInfo().Initial)
}

func TestVariable_DebugInfoIsShownByTheUI(t *testing.T) {
	v, _ := newTestVariable(t, KindList, TypeAny, false)
	require.NoError(t, v.Append("module/a", 0, testCapsule{}))
	require.NoError(t, v.Append("module/b", 0, alloytypes.Secret("hunter2")))

	// The UI gets the debug info as JSON.
	body, err := alloyjson.MarshalBody(v.debugInfo())
	require.NoError(t, err)

	require.Contains(t, string(body), `"module/a"`)
	require.Contains(t, string(body), "(secret)")
	require.NotContains(t, string(body), "hunter2")
}
