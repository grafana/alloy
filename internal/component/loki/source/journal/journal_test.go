//go:build linux && cgo && promtail_journal_enabled

package journal

import (
	"strconv"
	"strings"
	"testing"
	"time"

	cjournal "github.com/coreos/go-systemd/v22/journal"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokitest"
)

func TestJournal(t *testing.T) {
	t.Run("consumes journal messages", func(t *testing.T) {
		lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
			var (
				id   = uuid.New()
				recv = env.NewReceiver(t)
			)

			ctrl, _ := env.Run(t, "loki.source.journal", Arguments{
				ForwardTo: []loki.LogsReceiver{recv},
				MaxAge:    7 * time.Hour,
				Matches:   "ALLOY_TEST_ID=" + id.String(),
			})

			const numMessages = 10

			for i := range numMessages {
				err := cjournal.Send(strconv.Itoa(i), cjournal.PriInfo, map[string]string{
					"ALLOY_TEST_ID": id.String(),
				})
				require.NoError(t, err)
			}

			entries := recv.Next(t, numMessages)
			for i := range entries {
				require.Equal(t, strconv.Itoa(i), entries[i].Line)
			}

			expectedMetrics := `# HELP loki_source_journal_target_lines_total Total number of successful journal lines read
	# TYPE loki_source_journal_target_lines_total counter
	loki_source_journal_target_lines_total 10
	`
			err := testutil.GatherAndCompare(ctrl.PromRegistry, strings.NewReader(expectedMetrics))
			require.NoError(t, err)
		})
	})

	t.Run("job label from configured labels overrides component id", func(t *testing.T) {
		lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
			var (
				id   = uuid.New()
				recv = env.NewReceiver(t)
			)

			env.Run(t, "loki.source.journal", Arguments{
				ForwardTo: []loki.LogsReceiver{recv},
				MaxAge:    7 * time.Hour,
				Matches:   "ALLOY_TEST_ID=" + id.String(),
				Labels:    map[string]string{"job": "custom"},
			})

			err := cjournal.Send(strconv.Itoa(1), cjournal.PriInfo, map[string]string{
				"ALLOY_TEST_ID": id.String(),
			})
			require.NoError(t, err)

			entries := recv.Next(t, 1)
			require.Equal(t, model.LabelValue("custom"), entries[0].Labels["job"])
		})
	})
}
