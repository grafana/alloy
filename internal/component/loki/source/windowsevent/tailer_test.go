//go:build windows

package windowsevent

import (
	"os"
	"path"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/eventlog"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/loki/source/windowsevent/win_eventlog"
	"github.com/grafana/alloy/internal/loki/util"
	"github.com/grafana/alloy/internal/runtime/logging"
)

func TestTailer(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("go.opencensus.io/stats/view.(*worker).start"))

	const loggerName = "alloy_test"
	_ = eventlog.InstallAsEventCreate(loggerName, eventlog.Info|eventlog.Warning|eventlog.Error)
	wlog, err := eventlog.Open(loggerName)
	require.NoError(t, err)
	defer wlog.Close()

	t.Run("smoke", func(t *testing.T) {
		cfg := tailerConfig{
			eventlogName:       "Application",
			query:              "*[System[Provider[@Name='alloy_test']]]",
			bookmarkPath:       filepath.Join(t.TempDir(), "bookmark.xml"),
			bookmarkSyncPeriod: time.Second,
			pollInterval:       10 * time.Millisecond,
			labels:             model.LabelSet{"job": "windows"},
		}

		recv := loki.NewLogsReceiver()
		tl, err := newTailer(logging.NewSlogNop(), loki.NewFanout([]loki.LogsReceiver{recv}), nil, cfg)
		require.NoError(t, err)
		defer tl.Stop()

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
	})

	t.Run("stops when blocked", func(t *testing.T) {
		cfg := tailerConfig{
			eventlogName:       "Application",
			query:              "*[System[Provider[@Name='alloy_test']]]",
			bookmarkPath:       filepath.Join(t.TempDir(), "bookmark.xml"),
			bookmarkSyncPeriod: time.Second,
			pollInterval:       10 * time.Millisecond,
		}

		// Fanout sends to receivers in order, so once first has the entry the
		// tailer is blocked sending to blocked, which is never read.
		first := loki.NewLogsReceiver(loki.WithChannel(make(chan loki.Entry, 1)))
		blocked := loki.NewLogsReceiver()
		tl, err := newTailer(logging.NewSlogNop(), loki.NewFanout([]loki.LogsReceiver{first, blocked}), nil, cfg)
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
	})

	t.Run("resubscribes after fetch error", func(t *testing.T) {
		cfg := tailerConfig{
			eventlogName:       "Application",
			query:              "*[System[Provider[@Name='alloy_test']]]",
			bookmarkPath:       filepath.Join(t.TempDir(), "bookmark.xml"),
			bookmarkSyncPeriod: time.Second,
			pollInterval:       10 * time.Millisecond,
		}

		fetcher := &failingFetcher{
			fetcher: win_eventlog.NewEventFetcher(),
			failed:  make(chan struct{}),
		}
		recv := loki.NewLogsReceiver()
		tl, err := newTailerWithFetcher(logging.NewSlogNop(), loki.NewFanout([]loki.LogsReceiver{recv}), nil, cfg, fetcher)
		require.NoError(t, err)
		defer tl.Stop()

		before := "before " + time.Now().Format(time.RFC3339Nano)
		require.NoError(t, wlog.Info(2, before))

		select {
		case e := <-recv.Chan():
			require.Contains(t, e.Line, before)
		case <-time.After(3 * time.Second):
			require.FailNow(t, "failed waiting for event")
		}

		fetcher.fail.Store(true)
		select {
		case <-fetcher.failed:
		case <-time.After(3 * time.Second):
			require.FailNow(t, "failed waiting for fetch error")
		}

		// Written while the subscription is closed, so it is only read if the
		// tailer resubscribes from the bookmark.
		during := "during " + time.Now().Format(time.RFC3339Nano)
		require.NoError(t, wlog.Info(2, during))

		select {
		case e := <-recv.Chan():
			require.Contains(t, e.Line, during)
		case <-time.After(5 * time.Second):
			require.FailNow(t, "failed waiting for event after resubscribe")
		}
	})
}

// failingFetcher returns ERROR_EVT_CHANNEL_NOT_FOUND once after fail is set,
// as EvtNext does after a channel is re-registered.
type failingFetcher struct {
	fetcher *win_eventlog.EventFetcher
	fail    atomic.Bool
	failed  chan struct{}
}

func (f *failingFetcher) FetchEvents(subsHandle win_eventlog.EvtHandle, lang uint32) ([]win_eventlog.Event, []win_eventlog.EvtHandle, error) {
	if f.fail.CompareAndSwap(true, false) {
		close(f.failed)
		return nil, nil, windows.ERROR_EVT_CHANNEL_NOT_FOUND
	}
	return f.fetcher.FetchEvents(subsHandle, lang)
}

func TestBookmarkUpdate(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("go.opencensus.io/stats/view.(*worker).start"))

	var loggerName = "alloy_test"
	_ = eventlog.InstallAsEventCreate(loggerName, eventlog.Info|eventlog.Warning|eventlog.Error)
	wlog, err := eventlog.Open(loggerName)
	require.NoError(t, err)

	dirPath := "bookmarktest"
	filePath := path.Join(dirPath, "bookmark.xml")
	require.NoError(t, os.MkdirAll(path.Dir(filePath), 0700))
	defer func() {
		require.NoError(t, os.RemoveAll(dirPath))
	}()

	cfg := tailerConfig{
		locale:             0,
		eventlogName:       "Application",
		query:              "*",
		bookmarkPath:       filePath,
		bookmarkSyncPeriod: 1000 * time.Millisecond,
		pollInterval:       10 * time.Millisecond,
		labels:             util.MapToModelLabelSet(map[string]string{"job": "windows"}),
	}

	handle := loki.NewLogsReceiver()
	tl, err := newTailer(logging.NewSlogNop(), loki.NewFanout([]loki.LogsReceiver{handle}), nil, cfg)
	require.NoError(t, err)

	tm := time.Now().Format(time.RFC3339Nano)
	err = wlog.Info(2, tm)
	require.NoError(t, err)

	select {
	case e := <-handle.Chan():
		require.Equal(t, model.LabelValue("windows"), e.Labels["job"])
	case <-time.After(3 * time.Second):
		require.FailNow(t, "failed waiting for event")
	}
	tl.Stop()

	require.NoError(t, wlog.Close())

	content, err := os.ReadFile(filePath)
	require.NoError(t, err)
	// check that only the start because the RecordId changes
	require.Contains(t, string(content), "<BookmarkList>\r\n  <Bookmark Channel='Application' RecordId=")
}
