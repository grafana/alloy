package metric

import (
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

func TestHistogramExpiration(t *testing.T) {
	t.Parallel()
	cfg := &HistogramConfig{
		Common: CommonConfig{
			Description: "HELP ME!!!!!",
			MaxIdle:     1 * time.Second,
		},
	}

	hist := NewHistograms("test1", cfg)

	// Create a label and increment the histogram
	lbl1 := model.LabelSet{}
	lbl1["test"] = "app"
	hist.With(lbl1).Observe(23)

	// Collect the metrics, should still find the metric in the map
	collect(hist)
	assert.Contains(t, hist.metrics, lbl1.Fingerprint())

	time.Sleep(1100 * time.Millisecond) // Wait just past our max idle of 1 sec

	//Add another histogram with new label val
	lbl2 := model.LabelSet{}
	lbl2["test"] = "app2"
	hist.With(lbl2).Observe(2)

	// Collect the metrics, first histogram should have expired and removed, second should still be present
	collect(hist)
	assert.NotContains(t, hist.metrics, lbl1.Fingerprint())
	assert.Contains(t, hist.metrics, lbl2.Fingerprint())
}

func TestUnmarshalHistogramConfig(t *testing.T) {
	type testCase struct {
		name      string
		cfg       string
		expectErr bool
	}

	tests := []testCase{
		{
			name: "valid buckets",
			cfg: `
				name    = "hist"
				buckets = [0.1, 0.5, 1]
			`,
		},
		{
			name: "single bucket",
			cfg: `
				name    = "hist"
				buckets = [1]
			`,
		},
		{
			name: "empty buckets",
			cfg: `
				name    = "hist"
				buckets = []
			`,
		},
		{
			name: "empty name",
			cfg: `
				name    = ""
				buckets = [0.1, 0.5, 1]
			`,
			expectErr: true,
		},
		{
			name: "missing name",
			cfg: `
				buckets = [0.1, 0.5, 1]
			`,
			expectErr: true,
		},
		{
			name: "missing buckets",
			cfg: `
				name = "hist"
			`,
			expectErr: true,
		},
		{
			name: "max idle duration below 1s",
			cfg: `
				name              = "hist"
				buckets           = [0.1, 0.5, 1]
				max_idle_duration = "500ms"
			`,
			expectErr: true,
		},
		{
			name: "unsorted buckets",
			cfg: `
				name    = "hist"
				buckets = [1, 0.5]
			`,
			expectErr: true,
		},
		{
			name: "duplicate buckets",
			cfg: `
				name    = "hist"
				buckets = [0.5, 0.5]
			`,
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cfg HistogramConfig
			err := syntax.Unmarshal([]byte(tt.cfg), &cfg)
			if tt.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
