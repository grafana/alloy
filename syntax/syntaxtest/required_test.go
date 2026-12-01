package syntaxtest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The same settings, with `alloy` tags and with `mapstructure` tags.
type (
	alloyRetry struct {
		Path    string        `alloy:"path,attr"`
		Backoff time.Duration `alloy:"backoff,attr,optional"`
	}
	alloyArgs struct {
		Endpoint string     `alloy:"endpoint,attr"`
		Retry    alloyRetry `alloy:"retry_on_failure,block,optional"`
		Queue    int        `alloy:"queue_size,attr,optional"`
	}

	msRetry struct {
		Path    string        `mapstructure:"path"`
		Backoff time.Duration `mapstructure:"backoff"`
	}
	msArgs struct {
		Endpoint string  `mapstructure:"endpoint"`
		Retry    msRetry `mapstructure:"retry_on_failure"`
		Queue    int     `mapstructure:"queue_size"`
	}
	// msArgsUndeclared is msArgs without its RequiredFields.
	msArgsUndeclared struct {
		Endpoint string  `mapstructure:"endpoint"`
		Retry    msRetry `mapstructure:"retry_on_failure"`
		Queue    int     `mapstructure:"queue_size"`
	}

	// alloyArgsUndeclared is alloyArgs without its RequiredFields.
	alloyArgsUndeclared struct {
		Endpoint string     `alloy:"endpoint,attr"`
		Retry    alloyRetry `alloy:"retry_on_failure,block,optional"`
		Queue    int        `alloy:"queue_size,attr,optional"`
	}
	// alloyArgsWrong lists a setting that isn't required.
	alloyArgsWrong struct {
		Endpoint string `alloy:"endpoint,attr"`
		Queue    int    `alloy:"queue_size,attr,optional"`
	}
)

func (alloyArgs) RequiredFields() []string      { return []string{"endpoint"} }
func (alloyRetry) RequiredFields() []string     { return []string{"path"} }
func (msArgs) RequiredFields() []string         { return []string{"endpoint"} }
func (msRetry) RequiredFields() []string        { return []string{"path"} }
func (alloyArgsWrong) RequiredFields() []string { return []string{"endpoint", "queue_size"} }

func TestRequiredProblems(t *testing.T) {
	configs := []string{`
		endpoint   = "a"
		queue_size = 1
		retry_on_failure {
			path    = "p"
			backoff = "1s"
		}
	`}

	tests := []struct {
		name     string
		problems func() ([]string, error)
		expected []string
	}{
		{
			name:     "alloy tags with RequiredFields",
			problems: func() ([]string, error) { return requiredProblems[alloyArgs](configs, options{}) },
		},
		{
			name:     "mapstructure tags with RequiredFields",
			problems: func() ([]string, error) { return requiredProblems[msArgs](configs, options{}) },
		},
		{
			// Before a migration, `alloy` tags alone don't count, so the lists
			// must be written while decoding still follows them.
			name:     "alloy tags without RequiredFields",
			problems: func() ([]string, error) { return requiredProblems[alloyArgsUndeclared](configs, options{}) },
			expected: []string{
				"endpoint is required, but syntaxtest.alloyArgsUndeclared doesn't list it in RequiredFields",
				"If decoding is right, the methods are:",
				`  func (alloyArgsUndeclared) RequiredFields() []string { return []string{"endpoint"} }`,
			},
		},
		{
			// After a migration, a missing list makes nothing required, and
			// decoding agrees. Writing the lists before the migration is what
			// catches this.
			name:     "mapstructure tags without RequiredFields",
			problems: func() ([]string, error) { return requiredProblems[msArgsUndeclared](configs, options{}) },
		},
		{
			name: "RequiredFields lists a setting that isn't required",
			problems: func() ([]string, error) {
				return requiredProblems[alloyArgsWrong]([]string{`endpoint = "a"` + "\n" + `queue_size = 1`}, options{})
			},
			expected: []string{
				"queue_size is listed in syntaxtest.alloyArgsWrong.RequiredFields, but decoding succeeds without it",
				"If decoding is right, the methods are:",
				`  func (alloyArgsWrong) RequiredFields() []string { return []string{"endpoint"} }`,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			problems, err := tc.problems()
			require.NoError(t, err)
			require.Equal(t, tc.expected, problems)
		})
	}
}
