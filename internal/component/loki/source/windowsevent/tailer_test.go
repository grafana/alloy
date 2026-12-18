//go:build windows

package windowsevent

import (
	"os"
	"path"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"golang.org/x/sys/windows/svc/eventlog"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/runtime/logging"
)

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
		eventlogName:       "Application",
		query:              "*",
		bookmarkPath:       filePath,
		bookmarkSyncPeriod: time.Second,
		pollInterval:       10 * time.Millisecond,
		labels:             model.LabelSet{"job": "windows"},
	}

	handle := loki.NewLogsReceiver()
	tl, err := newTailer(logging.NewSlogNop(), handle, cfg)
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
