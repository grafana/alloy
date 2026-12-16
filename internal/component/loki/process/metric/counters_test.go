package metric

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

func TestCounterExpiration(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cfg := &CounterConfig{
			Common: CommonConfig{
				Description: "HELP ME!!!!!",
				MaxIdle:     1 * time.Second,
			},
			Action: "inc",
		}

		cnt := NewCounters("test1", cfg)

		// Create a label and increment the counter
		lbl1 := model.LabelSet{}
		lbl1["test"] = "i don't wanna make this a constant"
		cnt.With(lbl1).Inc()

		// Collect the metrics, should still find the metric in the map
		collect(cnt)
		assert.Contains(t, cnt.metrics, lbl1.Fingerprint())

		time.Sleep(1100 * time.Millisecond) // Wait just past our max idle of 1 sec

		//Add another counter with new label val
		lbl2 := model.LabelSet{}
		lbl2["test"] = "eat this linter"
		cnt.With(lbl2).Inc()

		// Collect the metrics, first counter should have expired and removed, second should still be present
		collect(cnt)
		assert.NotContains(t, cnt.metrics, lbl1.Fingerprint())
		assert.Contains(t, cnt.metrics, lbl2.Fingerprint())
	})
}

func collect(c prometheus.Collector) {
	done := make(chan struct{})
	collector := make(chan prometheus.Metric)

	go func() {
		defer close(done)
		c.Collect(collector)
	}()

	for {
		select {
		case <-collector:
		case <-done:
			return
		}
	}
}

func TestUnmarshalCounterConfig(t *testing.T) {
	type testCase struct {
		name      string
		cfg       string
		expectErr bool
	}

	tests := []testCase{
		{
			name: "action inc",
			cfg: `
				name   = "counter"
				action = "inc"
			`,
		},
		{
			name: "action add",
			cfg: `
				name   = "counter"
				action = "add"
			`,
		},
		{
			name: "match all",
			cfg: `
				name      = "counter"
				action    = "inc"
				match_all = true
			`,
		},
		{
			name: "count entry bytes",
			cfg: `
				name              = "counter"
				action            = "add"
				match_all         = true
				count_entry_bytes = true
			`,
		},
		{
			name: "empty name",
			cfg: `
				name   = ""
				action = "inc"
			`,
			expectErr: true,
		},
		{
			name: "missing name",
			cfg: `
				action = "inc"
			`,
			expectErr: true,
		},
		{
			name: "missing action",
			cfg: `
				name = "counter"
			`,
			expectErr: true,
		},
		{
			name: "invalid action",
			cfg: `
				name   = "counter"
				action = "foo"
			`,
			expectErr: true,
		},
		{
			name: "gauge only action",
			cfg: `
				name   = "counter"
				action = "dec"
			`,
			expectErr: true,
		},
		{
			name: "uppercase action",
			cfg: `
				name   = "counter"
				action = "INC"
			`,
			expectErr: true,
		},
		{
			name: "max idle duration below 1s",
			cfg: `
				name              = "counter"
				action            = "inc"
				max_idle_duration = "500ms"
			`,
			expectErr: true,
		},
		{
			name: "match all and value",
			cfg: `
				name      = "counter"
				action    = "inc"
				match_all = true
				value     = "foo"
			`,
			expectErr: true,
		},
		{
			name: "count entry bytes without match all",
			cfg: `
				name              = "counter"
				action            = "add"
				count_entry_bytes = true
			`,
			expectErr: true,
		},
		{
			name: "count entry bytes with inc",
			cfg: `
				name              = "counter"
				action            = "inc"
				match_all         = true
				count_entry_bytes = true
			`,
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cfg CounterConfig
			err := syntax.Unmarshal([]byte(tt.cfg), &cfg)
			if tt.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
