package buffer

import (
	"testing"
	"time"

	"github.com/alecthomas/units"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

func TestArgumentsDecode(t *testing.T) {
	cfg := `
		forward_to = []
		partition {
			name      = "4f1c2e9a-7b3d-4c1e-9a2f-0d6b8e5c1a7f"
			max_bytes = "8MiB"
			max_age   = "30m"
			lookback  = "5m"
		}
		partition {
			name = "rule-2"
		}
		active {
			selector = "{namespace=\"prod\"}"
			from     = "2026-12-01T10:02:00Z"
			until    = "2026-12-01T11:02:00Z"
		}
		active {
			selector   = "{namespace=\"dev\"}"
			from       = "2026-12-01T10:05:00Z"
			until      = "2026-12-01T11:05:00Z"
			id         = "7d2c9e41-0b6a-4f3e-8c15-2a9d4e6f8b07"
			partitions = ["rule-2"]
		}
	`
	var args Arguments
	require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))

	require.Equal(t, DefaultPartitionLabel, args.PartitionLabel)
	require.True(t, args.BlockOnOverflow)
	require.Equal(t, units.MiB, args.ReplayRateLimit)
	require.Equal(t, 5*time.Second, args.ForwardDrainTimeout)
	require.Equal(t, []PartitionArguments{
		{Name: "4f1c2e9a-7b3d-4c1e-9a2f-0d6b8e5c1a7f", MaxBytes: 8 * units.MiB, MaxAge: 30 * time.Minute, Lookback: 5 * time.Minute},
		{Name: "rule-2", MaxBytes: 64 * units.MiB, MaxAge: time.Hour, Lookback: 15 * time.Minute},
	}, args.Partitions)
	require.Len(t, args.Activations, 2)
	require.Equal(t, `{namespace="prod"}`, selectorString(args.Activations[0].Selector))
	require.Equal(t, time.Date(2026, 12, 1, 10, 2, 0, 0, time.UTC), args.Activations[0].From.UTC())
	require.Empty(t, args.Activations[0].ID)
	require.Nil(t, args.Activations[0].Partitions)
	require.Equal(t, "7d2c9e41-0b6a-4f3e-8c15-2a9d4e6f8b07", args.Activations[1].ID)
	require.Equal(t, []string{"rule-2"}, args.Activations[1].Partitions)
}

func TestArgumentsValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     string
		wantErr string
	}{
		{
			name:    "invalid partition label",
			cfg:     `partition_label = "not a label"`,
			wantErr: "is not a valid label name",
		},
		{
			name:    "zero rate limit",
			cfg:     `replay_rate_limit = "0B"`,
			wantErr: "replay_rate_limit must be greater than 0",
		},
		{
			name: "duplicate partition",
			cfg: `partition {
				name = "a"
			}
			partition {
				name = "a"
			}`,
			wantErr: `partition "a" is defined more than once`,
		},
		{
			name: "unsafe partition name",
			cfg: `partition {
				name = "../a"
			}`,
			wantErr: "must match",
		},
		{
			name: "max_bytes too small",
			cfg: `partition {
				name      = "a"
				max_bytes = "512KiB"
			}`,
			wantErr: "max_bytes must be at least",
		},
		{
			name: "lookback longer than max_age",
			cfg: `partition {
				name    = "a"
				max_age = "10m"
			}`,
			wantErr: "lookback must be greater than 0 and at most max_age",
		},
		{
			name: "until before from",
			cfg: `active {
				selector = "{app=\"a\"}"
				from     = "2026-12-01T11:00:00Z"
				until    = "2026-12-01T10:00:00Z"
			}`,
			wantErr: "until must be after from",
		},
		{
			name:    "negative forward_drain_timeout",
			cfg:     `forward_drain_timeout = "-1s"`,
			wantErr: "forward_drain_timeout must not be negative",
		},
		{
			name: "invalid activation id",
			cfg: `active {
				selector = "{app=\"a\"}"
				from     = "2026-12-01T10:00:00Z"
				until    = "2026-12-01T11:00:00Z"
				id       = "a b"
			}`,
			wantErr: `id "a b" must match`,
		},
		{
			name: "duplicate activation id",
			cfg: `active {
				selector = "{app=\"a\"}"
				from     = "2026-12-01T10:00:00Z"
				until    = "2026-12-01T11:00:00Z"
				id       = "x"
			}
			active {
				selector = "{app=\"b\"}"
				from     = "2026-12-01T10:00:00Z"
				until    = "2026-12-01T11:00:00Z"
				id       = "x"
			}`,
			wantErr: `active block id "x" is used more than once`,
		},
		{
			name: "duplicate activation",
			cfg: `active {
				selector = "{app=\"a\"}"
				from     = "2026-12-01T10:00:00Z"
				until    = "2026-12-01T11:00:00Z"
				id       = "x"
			}
			active {
				selector = "{app=\"a\"}"
				from     = "2026-12-01T10:00:00Z"
				until    = "2026-12-01T12:00:00Z"
				id       = "y"
			}`,
			wantErr: "with the same from are defined more than once",
		},
		{
			name: "empty partitions",
			cfg: `active {
				selector   = "{app=\"a\"}"
				from       = "2026-12-01T10:00:00Z"
				until      = "2026-12-01T11:00:00Z"
				partitions = []
			}`,
			wantErr: "partitions must not be empty",
		},
		{
			name: "unknown partition",
			cfg: `partition {
				name = "a"
			}
			active {
				selector   = "{app=\"a\"}"
				from       = "2026-12-01T10:00:00Z"
				until      = "2026-12-01T11:00:00Z"
				partitions = ["b"]
			}`,
			wantErr: `partition "b" isn't configured`,
		},
		{
			name: "invalid selector",
			cfg: `active {
				selector = "{app=\"a\"} | json"
				from     = "2026-12-01T10:00:00Z"
				until    = "2026-12-01T11:00:00Z"
			}`,
			wantErr: "unsupported stage in selector",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var args Arguments
			err := syntax.Unmarshal([]byte("forward_to = []\n"+tt.cfg), &args)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
