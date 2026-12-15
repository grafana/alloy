package metric

import (
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

func TestGaugeExpiration(t *testing.T) {
	t.Parallel()
	cfg := &GaugeConfig{
		Common: CommonConfig{
			Description: "HELP ME!!!!!",
			MaxIdle:     1 * time.Second,
		},
		Action: "inc",
	}

	gag := NewGauges("test1", cfg)

	// Create a label and increment the gauge
	lbl1 := model.LabelSet{}
	lbl1["test"] = "app"
	gag.With(lbl1).Inc()

	// Collect the metrics, should still find the metric in the map
	collect(gag)
	assert.Contains(t, gag.metrics, lbl1.Fingerprint())

	time.Sleep(1100 * time.Millisecond) // Wait just past our max idle of 1 sec

	//Add another gauge with new label val
	lbl2 := model.LabelSet{}
	lbl2["test"] = "app2"
	gag.With(lbl2).Inc()

	// Collect the metrics, first gauge should have expired and removed, second should still be present
	collect(gag)
	assert.NotContains(t, gag.metrics, lbl1.Fingerprint())
	assert.Contains(t, gag.metrics, lbl2.Fingerprint())
}

func TestUnmarshalGaugeConfig(t *testing.T) {
	type testCase struct {
		name      string
		cfg       string
		expectErr bool
	}

	tests := []testCase{
		{
			name: "action set",
			cfg: `
				name   = "gauge"
				action = "set"
			`,
		},
		{
			name: "action inc",
			cfg: `
				name   = "gauge"
				action = "inc"
			`,
		},
		{
			name: "action dec",
			cfg: `
				name   = "gauge"
				action = "dec"
			`,
		},
		{
			name: "action add",
			cfg: `
				name   = "gauge"
				action = "add"
			`,
		},
		{
			name: "action sub",
			cfg: `
				name   = "gauge"
				action = "sub"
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
				name = "gauge"
			`,
			expectErr: true,
		},
		{
			name: "invalid action",
			cfg: `
				name   = "gauge"
				action = "foo"
			`,
			expectErr: true,
		},
		{
			name: "uppercase action",
			cfg: `
				name   = "gauge"
				action = "INC"
			`,
			expectErr: true,
		},
		{
			name: "max idle duration below 1s",
			cfg: `
				name              = "gauge"
				action            = "inc"
				max_idle_duration = "500ms"
			`,
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cfg GaugeConfig
			err := syntax.Unmarshal([]byte(tt.cfg), &cfg)
			if tt.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
