//go:build windows

package windowsevent

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/loki/source/windowsevent/win_eventlog"
)

type tailerConfig struct {
	// LCID used to render event messages, 0 uses the default Windows locale.
	locale uint32
	// Channel to subscribe to, only used when query is not an XML query.
	eventlogName string
	// XPath or XML query selecting the events to read.
	query string
	// Use the event's creation time as the entry timestamp instead of the read time.
	useIncomingTimestamp bool
	// File the bookmark position is saved to.
	bookmarkPath string
	// How often the bookmark is saved to bookmarkPath.
	bookmarkSyncPeriod time.Duration
	// How often to check for new events.
	pollInterval time.Duration
	// Leave the event's EventData out of the log line.
	excludeEventData bool
	// Leave the rendered event message out of the log line.
	excludeEventMessage bool
	// Leave the event's UserData out of the log line.
	excludeUserData bool
	// Labels added to every entry.
	labels model.LabelSet
}

type tailer struct {
	subscription win_eventlog.EvtHandle
	handler      loki.LogsReceiver
	cfg          tailerConfig
	logger       *slog.Logger

	bm      *bookMark // bookmark to save positions.
	fetcher *win_eventlog.EventFetcher

	done chan struct{}
	wg   sync.WaitGroup
	err  error
}

// newTailer creates a new windows event tailer, that will fetch windows event logs and send them to Loki.
func newTailer(
	logger *slog.Logger,
	handler loki.LogsReceiver,
	cfg tailerConfig,
) (*tailer, error) {
	bm, err := newBookMark(cfg.bookmarkPath)
	if err != nil {
		return nil, fmt.Errorf("failed to create bookmark using path=%s: %w", cfg.bookmarkPath, err)
	}

	if cfg.query == "" {
		cfg.query = "*"
	}

	t := &tailer{
		done:    make(chan struct{}),
		cfg:     cfg,
		bm:      bm,
		logger:  logger,
		handler: handler,
		fetcher: win_eventlog.NewEventFetcher(),
	}

	var subsHandle win_eventlog.EvtHandle
	if bm.isNew {
		subsHandle, err = win_eventlog.EvtSubscribe(logger, cfg.eventlogName, cfg.query)
	} else {
		subsHandle, err = win_eventlog.EvtSubscribeWithBookmark(logger, cfg.eventlogName, cfg.query, bm.handle)
	}

	if err != nil {
		return nil, fmt.Errorf("error subscribing to windows events: %w", err)
	}
	t.subscription = subsHandle

	if t.cfg.pollInterval == 0 {
		t.cfg.pollInterval = 3 * time.Second
	}

	t.wg.Go(t.loop)
	t.wg.Go(func() { t.updateBookmark(cfg.bookmarkSyncPeriod) })
	return t, nil
}

// loop fetches new events and send them to via the Loki client.
func (t *tailer) loop() {
	interval := time.NewTicker(t.cfg.pollInterval)
	defer interval.Stop()

	for {
	loop:
		for {
			// fetch events until there's no more.
			events, handles, err := t.fetcher.FetchEvents(t.subscription, t.cfg.locale)
			if err != nil {
				if err != win_eventlog.ERROR_NO_MORE_ITEMS {
					t.err = err
					t.logger.Error("error fetching events", "err", err)
				}
				break loop
			}
			t.err = nil
			// we have received events to handle.
			for _, entry := range t.renderEntries(events) {
				t.handler.Chan() <- entry
			}
			if len(handles) != 0 {
				err = t.bm.update(handles[len(handles)-1])
				if err != nil {
					t.err = err
					t.logger.Error("error updating in-memory bookmark", "err", err)
				}
			}
			win_eventlog.Close(handles)
		}
		// no more messages we wait for next poll timer tick.
		select {
		case <-t.done:
			return
		case <-interval.C:
		}
	}
}

func (t *tailer) updateBookmark(bookmarkSyncPeriod time.Duration) {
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

func (t *tailer) saveBookmarkPosition() {
	if err := t.bm.save(); err != nil {
		t.err = err
		t.logger.Error("error saving bookmark", "err", err)
	}
}

// renderEntries renders Loki entries from windows event logs
func (t *tailer) renderEntries(events []win_eventlog.Event) []loki.Entry {
	res := make([]loki.Entry, 0, len(events))
	for _, event := range events {
		entry := loki.NewEntry(make(model.LabelSet), push.Entry{})
		entry.Timestamp = time.Now()

		if t.cfg.useIncomingTimestamp {
			timeStamp, err := time.Parse(time.RFC3339Nano, fmt.Sprintf("%v", event.TimeCreated.SystemTime))
			if err != nil {
				t.logger.Warn("error parsing timestamp", "err", err)
			} else {
				entry.Timestamp = timeStamp
			}
		}

		// Add constant labels
		for k, v := range t.cfg.labels {
			if v == "" || strings.HasPrefix(string(k), "__") {
				continue
			}
			entry.Labels[k] = v
		}

		// discover labels
		if channel := model.LabelValue(event.Channel); channel != "" && channel.IsValid() {
			entry.Labels["channel"] = channel
		}
		if computer := model.LabelValue(event.Computer); computer != "" && computer.IsValid() {
			entry.Labels["computer"] = computer
		}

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

func (t *tailer) Stop() error {
	close(t.done)
	t.wg.Wait()
	t.saveBookmarkPosition()
	return t.err
}
