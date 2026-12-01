package syntaxtest

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

type retry struct {
	Enabled bool          `mapstructure:"enabled"`
	Backoff time.Duration `mapstructure:"backoff"`
}

type config struct {
	Endpoint string  `mapstructure:"endpoint"`
	Retry    retry   `mapstructure:"retry_on_failure"`
	Headers  []retry `mapstructure:"header"`
	Queue    int     `mapstructure:"queue_size"`
}

func init() {
	syntax.RegisterAlloyName[config]("queue_size", "max_queue")
}

// This is how a component's test uses the package.
func TestTestDecode(t *testing.T) {
	TestDecode(t, []Case[config]{
		{
			Name: "every setting",
			Config: `
				endpoint  = "a"
				max_queue = 1
				retry_on_failure {
					enabled = true
					backoff = "1s"
				}
				header {
					enabled = true
					backoff = "2s"
				}
			`,
			Expected: config{
				Endpoint: "a",
				Queue:    1,
				Retry:    retry{Enabled: true, Backoff: time.Second},
				Headers:  []retry{{Enabled: true, Backoff: 2 * time.Second}},
			},
		},
		{
			Name:     "the upstream name of an aliased setting",
			Config:   `queue_size = 2`,
			Expected: config{Queue: 2},
		},
		{
			Name:   "unknown setting",
			Config: `retry = true`,
			Error:  `unrecognized attribute name "retry"`,
		},
	})
}

func TestUncovered(t *testing.T) {
	ty := reflect.TypeFor[config]()
	none := options{}

	t.Run("each name of an alias counts separately", func(t *testing.T) {
		require.Equal(t, []string{"retry_on_failure", "retry_on_failure.enabled", "retry_on_failure.backoff", "header", "header.enabled", "header.backoff", "queue_size"},
			uncovered(ty, []string{`endpoint = "a"` + "\n" + `max_queue = 1`}, none))
	})

	t.Run("a block's settings are tracked separately from the block", func(t *testing.T) {
		require.Equal(t, []string{"retry_on_failure.backoff", "header", "header.enabled", "header.backoff", "max_queue", "queue_size"},
			uncovered(ty, []string{`endpoint = "a"` + "\n" + `retry_on_failure { enabled = true }`}, none))
	})

	t.Run("ignored types, as blocks and repeated blocks", func(t *testing.T) {
		require.Equal(t, []string{"endpoint"},
			uncovered(ty, []string{`max_queue = 1` + "\n" + `queue_size = 1`}, options{
				ignoreTypes: map[reflect.Type]struct{}{reflect.TypeFor[retry](): {}},
			}))
	})

	t.Run("enum blocks are named after the enum", func(t *testing.T) {
		type stage struct {
			CRI *retry `alloy:"cri,block,optional"`
		}
		type withEnum struct {
			Stages []stage `alloy:"stage,enum,optional"`
		}
		require.Equal(t, []string{"stage.cri.backoff"},
			uncovered(reflect.TypeFor[withEnum](), []string{`stage.cri { enabled = true }`}, none))
	})
}
