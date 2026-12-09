package deps

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLabelMatchers(t *testing.T) {
	require.Equal(t, `alloy_test_name="my-test"`, labelMatchers("my-test", nil))
	require.Equal(t,
		`alloy_test_name="my-test",a="1",b="say \"hi\" \\ bye"`,
		labelMatchers("my-test", map[string]string{"b": `say "hi" \ bye`, "a": "1"}),
	)
}
