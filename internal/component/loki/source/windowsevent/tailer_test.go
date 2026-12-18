//go:build windows

package windowsevent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"golang.org/x/sys/windows/svc/eventlog"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/runtime/logging"
)

func TestTailer(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	const loggerName = "alloy_test"
	_ = eventlog.InstallAsEventCreate(loggerName, eventlog.Info|eventlog.Warning|eventlog.Error)
	wlog, err := eventlog.Open(loggerName)
	require.NoError(t, err)
	defer wlog.Close()

	t.Run("smoke", func(t *testing.T) {
		bookmarkPath := filepath.Join(t.TempDir(), "bookmark.xml")
		cfg := tailerConfig{
			eventlogName:       "Application",
			query:              "*[System[Provider[@Name='alloy_test']]]",
			bookmarkPath:       bookmarkPath,
			bookmarkSyncPeriod: time.Second,
			pollInterval:       10 * time.Millisecond,
			labels:             model.LabelSet{"job": "windows"},
		}

		recv := loki.NewLogsReceiver()
		tl, err := newTailer(logging.NewSlogNop(), loki.NewFanout([]loki.LogsReceiver{recv}), cfg)
		require.NoError(t, err)

		msg := "smoke " + time.Now().Format(time.RFC3339Nano)
		require.NoError(t, wlog.Info(2, msg))

		select {
		case e := <-recv.Chan():
			require.Equal(t, model.LabelValue("windows"), e.Labels["job"])
			require.Equal(t, model.LabelValue("Application"), e.Labels["channel"])
			require.Contains(t, e.Line, msg)
		case <-time.After(3 * time.Second):
			require.FailNow(t, "failed waiting for event")
		}

		tl.Stop()

		content, err := os.ReadFile(bookmarkPath)
		require.NoError(t, err)
		// RecordId changes between runs, so only check up to it.
		require.Contains(t, string(content), "<BookmarkList>\r\n  <Bookmark Channel='Application' RecordId=")
	})

	t.Run("stops when blocked", func(t *testing.T) {
		bookmarkPath := filepath.Join(t.TempDir(), "bookmark.xml")
		cfg := tailerConfig{
			eventlogName:       "Application",
			query:              "*[System[Provider[@Name='alloy_test']]]",
			bookmarkPath:       bookmarkPath,
			bookmarkSyncPeriod: time.Second,
			pollInterval:       10 * time.Millisecond,
		}

		// Fanout sends to receivers in order, so once first has the entry the
		// tailer is blocked sending to blocked, which is never read.
		first := loki.NewLogsReceiver(loki.WithChannel(make(chan loki.Entry, 1)))
		blocked := loki.NewLogsReceiver()
		tl, err := newTailer(logging.NewSlogNop(), loki.NewFanout([]loki.LogsReceiver{first, blocked}), cfg)
		require.NoError(t, err)

		require.NoError(t, wlog.Info(2, "blocked "+time.Now().Format(time.RFC3339Nano)))

		select {
		case <-first.Chan():
		case <-time.After(3 * time.Second):
			require.FailNow(t, "failed waiting for event")
		}

		stopped := make(chan struct{})
		go func() {
			tl.Stop()
			close(stopped)
		}()

		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			require.FailNow(t, "tailer did not stop while blocked sending")
		}

		// The blocked entry was never fully sent, so the bookmark has no position.
		content, err := os.ReadFile(bookmarkPath)
		require.NoError(t, err)
		require.Equal(t, "", string(content))
	})
}
