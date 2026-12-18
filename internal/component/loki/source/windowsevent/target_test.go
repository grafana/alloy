//go:build windows

package windowsevent

import (
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/eventlog"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/loki/source/windowsevent/win_eventlog"
	"github.com/grafana/alloy/internal/loki/promtail/scrapeconfig"
	"github.com/grafana/alloy/internal/loki/util"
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

	scrapeConfig := &scrapeconfig.WindowsEventsTargetConfig{
		Locale:               0,
		EventlogName:         "Application",
		Query:                "*",
		UseIncomingTimestamp: false,
		BookmarkPath:         filePath,
		PollInterval:         10 * time.Millisecond,
		ExcludeEventData:     false,
		ExcludeEventMessage:  false,
		ExcludeUserData:      false,
		Labels:               util.MapToModelLabelSet(map[string]string{"job": "windows"}),
	}

	handle := loki.NewLogsReceiver()
	winTarget, err := NewTarget(logging.NewSlogNop(), handle, nil, scrapeConfig, 1000*time.Millisecond)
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
	winTarget.Stop()

	require.NoError(t, wlog.Close())

	content, err := os.ReadFile(filePath)
	require.NoError(t, err)
	// check that only the start because the RecordId changes
	require.Contains(t, string(content), "<BookmarkList>\r\n  <Bookmark Channel='Application' RecordId=")
}

func TestResubscribeAfterChannelNotFound(t *testing.T) {
	log, err := eventlog.Open("alloy_test")
	require.NoError(t, err)
	defer log.Close()

	bm, err := newBookMark(filepath.Join(t.TempDir(), "bookmark.xml"))
	require.NoError(t, err)
	defer win_eventlog.Close([]win_eventlog.EvtHandle{bm.handle})

	entries := make(chan loki.Entry, 2)
	target := &Target{
		cfg: &scrapeconfig.WindowsEventsTargetConfig{
			Query: `<QueryList><Query Id="0">
				<Select Path="Application">*[System[Provider[@Name='alloy_test'] and EventID=706]]</Select>
				<Select Path="System">*[System[Provider[@Name='alloy_test'] and EventID=706]]</Select>
			</Query></QueryList>`,
		},
		logger:      logging.NewSlogNop(),
		handler:     loki.NewLogsReceiver(loki.WithChannel(entries)),
		bm:          bm,
		fetchEvents: win_eventlog.NewEventFetcher().FetchEvents,
	}
	require.NoError(t, target.subscribe())
	defer target.closeSubscription()

	readEvent := func(message string) {
		t.Helper()
		require.Eventually(t, func() bool {
			target.poll()
			return len(entries) > 0
		}, 3*time.Second, 10*time.Millisecond)
		require.Contains(t, (<-entries).Line, message)
	}
	require.NoError(t, log.Info(706, "before outage"))
	readEvent("before outage")
	require.NotZero(t, target.subscription, "an idle poll should keep the subscription")

	// Simulate EvtNext failing without unregistering an actual Windows channel.
	fetch := target.fetchEvents
	target.fetchEvents = func(win_eventlog.EvtHandle, uint32) ([]win_eventlog.Event, []win_eventlog.EvtHandle, error) {
		return nil, nil, windows.ERROR_EVT_CHANNEL_NOT_FOUND
	}
	target.poll()
	require.Zero(t, target.subscription)
	target.fetchEvents = fetch

	query := target.cfg.Query
	target.cfg.Query = `<QueryList><Query Id="0"><Select Path="AlloyMissingChannel">*</Select></Query></QueryList>`
	target.poll()
	require.Zero(t, target.subscription)
	require.Error(t, target.err.Load())

	// This event is only delivered if we resume from the in-memory bookmark.
	require.NoError(t, log.Info(706, "during outage"))
	target.cfg.Query = query
	readEvent("during outage")
	require.NoError(t, target.err.Load())
}
