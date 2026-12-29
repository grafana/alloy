package common_test

import (
	"testing"

	alloy_regexp "github.com/grafana/alloy/internal/component/common/regexp"
	"github.com/grafana/alloy/internal/converter/internal/common"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
	"github.com/grafana/alloy/syntax/token/builder"
	"github.com/stretchr/testify/require"
)

func TestDefaultValue(t *testing.T) {
	var explicitDefault defaultingType
	explicitDefault.SetToDefault()

	require.Equal(t, explicitDefault, common.DefaultValue[defaultingType]())
}

type defaultingType struct {
	Number int
}

var _ syntax.Defaulter = (*defaultingType)(nil)

func (dt *defaultingType) SetToDefault() {
	dt.Number = 42
}

func TestAlloyTypesOverrideHook(t *testing.T) {
	type config struct {
		Pattern  alloy_regexp.Regexp            `alloy:"pattern,attr,optional"`
		Password alloytypes.Secret              `alloy:"password,attr,optional"`
		Headers  map[string][]alloytypes.Secret `alloy:"headers,attr,optional"`
		Keys     []alloytypes.Secret            `alloy:"keys,attr,optional"`
		Name     string                         `alloy:"name,attr,optional"`
	}

	hook := common.GetAlloyTypesOverrideHook()
	require.Equal(t, "", hook(alloytypes.Secret("")))
	require.Equal(t, alloy_regexp.Regexp{}, hook(alloy_regexp.Regexp{}))

	f := builder.NewFile()
	f.Body().SetValueOverrideHook(func(v any) any {
		if v == "" {
			return "overridden"
		}
		return hook(v)
	})
	f.Body().AppendFrom(config{})
	require.Equal(t, `name = "overridden"`, string(f.Bytes()))

	f = builder.NewFile()
	f.Body().SetValueOverrideHook(hook)
	f.Body().AppendFrom(config{Pattern: *alloy_regexp.MustCompile("abc"), Password: "test"})
	require.Equal(t, "pattern  = \"abc\"\npassword = \"test\"", string(f.Bytes()))
}

func TestRequiredEmptySecret(t *testing.T) {
	f := builder.NewFile()
	f.Body().SetValueOverrideHook(common.GetAlloyTypesOverrideHook())
	f.Body().AppendFrom(struct {
		Token alloytypes.Secret `alloy:"token,attr"`
	}{})
	require.Equal(t, `token = ""`, string(f.Bytes()))
}
