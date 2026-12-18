//go:build windows

package windowsevent

import (
	"context"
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
	logger       *slog.Logger
	fanout       *loki.Fanout
	subscription win_eventlog.EvtHandle
	cfg          tailerConfig

	// bookmark to save positions.
	bm      *bookMark
	fetcher *win_eventlog.EventFetcher

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// newTailer creates a new windows event tailer, that will fetch windows event logs.
func newTailer(
	logger *slog.Logger,
	fanout *loki.Fanout,
	cfg tailerConfig,
) (*tailer, error) {

	bm, err := newBookMark(cfg.bookmarkPath, logger, cfg.bookmarkSyncPeriod)
	if err != nil {
		return nil, fmt.Errorf("failed to create bookmark using path=%s: %w", cfg.bookmarkPath, err)
	}

	if cfg.query == "" {
		cfg.query = "*"
	}

	ctx, cancel := context.WithCancel(context.Background())

	t := &tailer{
		cfg:     cfg,
		bm:      bm,
		logger:  logger,
		fanout:  fanout,
		fetcher: win_eventlog.NewEventFetcher(logger),
		ctx:     ctx,
		cancel:  cancel,
	}

	if bm.isEmpty() {
		t.subscription, err = win_eventlog.EvtSubscribe(logger, cfg.eventlogName, cfg.query)
	} else {
		t.subscription, err = win_eventlog.EvtSubscribeWithBookmark(logger, cfg.eventlogName, cfg.query, bm.handle)
	}
	if err != nil {
		bm.Stop()
		return nil, fmt.Errorf("error subscribing to windows events: %w", err)
	}

	if t.cfg.pollInterval == 0 {
		t.cfg.pollInterval = 3 * time.Second
	}

	t.wg.Go(t.loop)
	return t, nil
}

// loop reads events from the subscription until the tailer is stopped.
func (t *tailer) loop() {
	for {
		events, handles, err := t.fetcher.FetchEvents(t.subscription, t.cfg.locale)
		if err != nil {
			if err != win_eventlog.ERROR_NO_MORE_ITEMS {
				t.logger.Error("error fetching events", "err", err)
			}
			select {
			case <-t.ctx.Done():
				return
			case <-time.After(t.cfg.pollInterval):
			}
			continue
		}

		if err := t.sendEvents(events); err != nil {
			// Stopped while sending, the bookmark stays at the last fully sent batch.
			win_eventlog.Close(handles)
			return
		}
		if len(handles) != 0 {
			t.bm.update(handles[len(handles)-1])
		}
		win_eventlog.Close(handles)
	}
}

// sendEvents converts events to Loki entries and sends them one by one. It returns an error if the tailer is stopped while sending.
func (t *tailer) sendEvents(events []win_eventlog.Event) error {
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
			t.logger.Error("error formatting event, dropping it", "err", err)
			continue
		}
		entry.Line = line

		if err := t.fanout.Send(t.ctx, entry); err != nil {
			return err
		}
	}
	return nil
}

func (t *tailer) Stop() {
	t.cancel()
	t.wg.Wait()
	t.bm.Stop()
}
