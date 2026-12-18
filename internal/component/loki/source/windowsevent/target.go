//go:build windows

// This code is adapted from loki/promtail. Last revision used to port changes to Alloy was v1.6.2-0.20231004111112-07cbef92268a.

package windowsevent

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/relabel"
	"go.uber.org/atomic"
	"golang.org/x/sys/windows"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/loki/source/windowsevent/win_eventlog"
	"github.com/grafana/alloy/internal/loki/promtail/scrapeconfig"
)

type Target struct {
	subscription  win_eventlog.EvtHandle
	handler       loki.LogsReceiver
	cfg           *scrapeconfig.WindowsEventsTargetConfig
	relabelConfig []*relabel.Config
	logger        *slog.Logger

	bm          *bookMark // bookmark to save positions.
	fetchEvents func(win_eventlog.EvtHandle, uint32) ([]win_eventlog.Event, []win_eventlog.EvtHandle, error)

	done chan struct{}
	wg   sync.WaitGroup
	err  atomic.Error
}

// NewTarget create a new windows targets, that will fetch windows event logs and send them to Loki.
func NewTarget(
	logger *slog.Logger,
	handler loki.LogsReceiver,
	relabel []*relabel.Config,
	cfg *scrapeconfig.WindowsEventsTargetConfig,
	bookmarkSyncPeriod time.Duration,
) (*Target, error) {
	bm, err := newBookMark(cfg.BookmarkPath)
	if err != nil {
		return nil, fmt.Errorf("failed to create bookmark using path=%s: %w", cfg.BookmarkPath, err)
	}

	t := &Target{
		done:          make(chan struct{}),
		cfg:           cfg,
		bm:            bm,
		relabelConfig: relabel,
		logger:        logger,
		handler:       handler,
		fetchEvents:   win_eventlog.NewEventFetcher().FetchEvents,
	}

	if cfg.Query == "" {
		cfg.Query = "*"
	}

	if err := t.subscribe(); err != nil {
		win_eventlog.Close([]win_eventlog.EvtHandle{bm.handle})
		return nil, fmt.Errorf("error subscribing to windows events: %w", err)
	}

	if t.cfg.PollInterval == 0 {
		t.cfg.PollInterval = 3 * time.Second
	}

	t.wg.Go(t.loop)
	t.wg.Go(func() { t.updateBookmark(bookmarkSyncPeriod) })
	return t, nil
}

func (t *Target) subscribe() error {
	var err error
	if t.bm.isNew {
		t.subscription, err = win_eventlog.EvtSubscribe(t.logger, t.cfg.EventlogName, t.cfg.Query)
	} else {
		t.subscription, err = win_eventlog.EvtSubscribeWithBookmark(t.logger, t.cfg.EventlogName, t.cfg.Query, t.bm.handle)
	}
	return err
}

func (t *Target) closeSubscription() {
	if t.subscription != 0 {
		if err := win_eventlog.Close([]win_eventlog.EvtHandle{t.subscription}); err != nil {
			t.logger.Warn("error closing windows event subscription", "err", err)
		}
		t.subscription = 0
	}
}

func (t *Target) loop() {
	interval := time.NewTicker(t.cfg.PollInterval)
	defer interval.Stop()
	defer t.closeSubscription()

	for {
		t.poll()
		select {
		case <-t.done:
			return
		case <-interval.C:
		}
	}
}

func (t *Target) poll() {
	for {
		// Stop between batches even if a restored subscription has a backlog.
		select {
		case <-t.done:
			return
		default:
		}

		if t.subscription == 0 {
			err := t.subscribe()
			t.err.Store(err)
			if err != nil {
				t.logger.Error("error resubscribing to windows events", "err", err)
				return
			}
		}

		events, handles, err := t.fetchEvents(t.subscription, t.cfg.Locale)
		if err != nil {
			switch err {
			case win_eventlog.ERROR_NO_MORE_ITEMS:
				return
			case windows.ERROR_EVT_CHANNEL_NOT_FOUND, windows.ERROR_EVT_PUBLISHER_DISABLED,
				windows.ERROR_EVT_PUBLISHER_METADATA_NOT_FOUND:
				// Re-registering a channel can invalidate the subscription permanently.
				// Reopen it from the current bookmark on the next poll.
				t.closeSubscription()
			}
			t.err.Store(err)
			t.logger.Error("error fetching events", "err", err)
			return
		}
		t.err.Store(nil)
		for _, entry := range t.renderEntries(events) {
			t.handler.Chan() <- entry
		}
		if len(handles) != 0 {
			err = t.bm.update(handles[len(handles)-1])
			if err != nil {
				t.err.Store(err)
				t.logger.Error("error updating in-memory bookmark", "err", err)
			}
		}
		win_eventlog.Close(handles)
	}
}

func (t *Target) updateBookmark(bookmarkSyncPeriod time.Duration) {
	bookmarkTick := time.NewTicker(bookmarkSyncPeriod)
	defer bookmarkTick.Stop()

	for {
		select {
		case <-bookmarkTick.C:
			t.saveBookmarkPosition()
		case <-t.done:
			return
		}
	}
}

func (t *Target) saveBookmarkPosition() {
	if err := t.bm.save(); err != nil {
		t.err.Store(err)
		t.logger.Error("error saving bookmark", "err", err)
	}
}

// renderEntries renders Loki entries from windows event logs
func (t *Target) renderEntries(events []win_eventlog.Event) []loki.Entry {
	res := make([]loki.Entry, 0, len(events))
	lbs := labels.NewBuilder(labels.EmptyLabels())
	for _, event := range events {
		entry := loki.NewEntry(make(model.LabelSet), push.Entry{})

		entry.Timestamp = time.Now()
		if t.cfg.UseIncomingTimestamp {
			timeStamp, err := time.Parse(time.RFC3339Nano, fmt.Sprintf("%v", event.TimeCreated.SystemTime))
			if err != nil {
				t.logger.Warn("error parsing timestamp", "err", err)
			} else {
				entry.Timestamp = timeStamp
			}
		}
		// Add constant labels
		for k, v := range t.cfg.Labels {
			lbs.Set(string(k), string(v))
		}
		// discover labels
		if channel := model.LabelValue(event.Channel); channel != "" && channel.IsValid() {
			lbs.Set("channel", event.Channel)
		}
		if computer := model.LabelValue(event.Computer); computer != "" && computer.IsValid() {
			lbs.Set("computer", event.Computer)
		}
		// apply relabelings.
		lb := labels.NewBuilder(lbs.Labels())
		var processed labels.Labels
		if relabel.ProcessBuilder(lb, t.relabelConfig...) {
			processed = lb.Labels()
		} else {
			processed = labels.EmptyLabels()
		}

		processed.Range(func(l labels.Label) {
			if strings.HasPrefix(l.Name, "__") {
				return
			}
			entry.Labels[model.LabelName(l.Name)] = model.LabelValue(l.Value)

		})

		line, err := formatLine(t.cfg, event)
		if err != nil {
			t.logger.Warn("error formatting event", "err", err)
			continue
		}
		entry.Line = line
		res = append(res, entry)
	}
	return res
}

func (t *Target) Stop() error {
	close(t.done)
	t.wg.Wait()
	t.saveBookmarkPosition()
	win_eventlog.Close([]win_eventlog.EvtHandle{t.bm.handle})
	return t.err.Load()
}
