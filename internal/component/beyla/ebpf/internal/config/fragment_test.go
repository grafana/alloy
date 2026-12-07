package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax/parser"
	"github.com/grafana/alloy/syntax/vm"
)

func TestValidateFragment(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr string
	}{
		{
			name:   "a fragment with discovery is valid",
			config: Config{Discovery: Discovery{Instrument: Services{{Name: "a", OpenPorts: "1"}}}},
		},
		{
			name:   "a rule that spans configs is left for the merged result",
			config: Config{Metrics: Metrics{Features: []string{"application"}}},
		},
		{
			name:    "deprecated blocks are not supported",
			config:  Config{Discovery: Discovery{Services: Services{{Name: "a", OpenPorts: "1"}}}},
			wantErr: "beyla.config doesn't support the deprecated discovery.services",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.ValidateFragment()

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			require.Empty(t, tt.config.TracePrinter, "a fragment must not get a default that overrides earlier configs")
		})
	}
}

func TestFragment_String(t *testing.T) {
	enabled := true

	tests := []struct {
		name     string
		fragment Fragment
		want     string
	}{
		{"an empty fragment", Fragment{}, ""},
		{"nothing set", Fragment{Config: &Config{}}, ""},
		{
			name: "only what is set",
			fragment: Fragment{Config: &Config{
				LogLevel: "debug",
				Discovery: Discovery{
					PollInterval: 5 * time.Second,
					Instrument:   Services{{Name: "payments", OpenPorts: "8080"}, {Name: "checkout"}},
				},
				Metrics:    Metrics{Features: []string{"application", "network"}},
				Attributes: Attributes{ExtraGroupAttributes: map[string][]string{"b": {"y"}, "a": {"x"}}},
				Exceptions: &Exceptions{Enabled: &enabled},
			}},
			want: `exceptions {
  enabled = true
}
log_level = "debug"
attributes {
  extra_group_attributes = {"a" = ["x"], "b" = ["y"]}
}
discovery {
  instrument {
    name = "payments"
    open_ports = "8080"
  }
  instrument {
    name = "checkout"
  }
  poll_interval = "5s"
}
metrics {
  features = ["application", "network"]
}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, tt.fragment.String())
		})
	}
}

func TestFragment_CanBePassedToConfigs(t *testing.T) {
	file, err := parser.ParseFile("test.alloy", []byte(`
		log_level = "info"
		configs   = [first, second]
		metrics {
			features = ["application"]
		}
	`))
	require.NoError(t, err)

	scope := vm.NewScope(map[string]any{
		"first":  Fragment{Config: &Config{LogLevel: "debug"}},
		"second": Fragment{Config: &Config{Discovery: Discovery{Instrument: Services{{Name: "a", OpenPorts: "1"}}}}},
	})

	var args Arguments
	require.NoError(t, vm.New(file).Evaluate(scope, &args))
	require.Len(t, args.Configs, 2)

	// The inline block needs discovery, which only the second config has: that
	// rule is checked on the merged result, not when the block is decoded.
	effective, err := args.Effective()
	require.NoError(t, err)
	require.Equal(t, "info", effective.Config.LogLevel)
	require.Equal(t, "a", effective.Config.Discovery.Instrument[0].Name)
}
