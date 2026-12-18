//go:build windows

package windowsevent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/grafana/dskit/backoff"
	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/relabel"
	"golang.org/x/sys/windows"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/loki/source/windowsevent/win_eventlog"
)

var restartBackoff = backoff.Config{
	MinBackoff: time.Second,
	MaxBackoff: time.Minute,
}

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
	logger        *slog.Logger
	fanout        *loki.Fanout
	subscription  win_eventlog.EvtHandle
	relabelConfig []*relabel.Config
	cfg           tailerConfig

	// bookmark to save positions.
	bm      *bookMark
	fetcher eventFetcher

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type eventFetcher interface {
	FetchEvents(subsHandle win_eventlog.EvtHandle, lang uint32) ([]win_eventlog.Event, []win_eventlog.EvtHandle, error)
}

// newTailer creates a new windows event tailer, that will fetch windows event logs.
func newTailer(
	logger *slog.Logger,
	fanout *loki.Fanout,
	relabel []*relabel.Config,
	cfg tailerConfig,
) (*tailer, error) {
	return newTailerWithFetcher(logger, fanout, relabel, cfg, win_eventlog.NewEventFetcher())
}

func newTailerWithFetcher(
	logger *slog.Logger,
	fanout *loki.Fanout,
	relabel []*relabel.Config,
	cfg tailerConfig,
	fetcher eventFetcher,
) (*tailer, error) {
	sigEvent, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(sigEvent)

	bm, err := newBookMark(cfg.bookmarkPath, logger, cfg.bookmarkSyncPeriod)
	if err != nil {
		return nil, fmt.Errorf("failed to create bookmark using path=%s: %w", cfg.bookmarkPath, err)
	}

	if cfg.query == "" {
		cfg.query = "*"
	}

	ctx, cancel := context.WithCancel(context.Background())

	t := &tailer{
		cfg:           cfg,
		bm:            bm,
		relabelConfig: relabel,
		logger:        logger,
		fanout:        fanout,
		fetcher:       fetcher,
		ctx:           ctx,
		cancel:        cancel,
	}

	if err := t.subscribe(); err != nil {
		bm.Stop()
		return nil, fmt.Errorf("error subscribing to windows events: %w", err)
	}

	if t.cfg.pollInterval == 0 {
		t.cfg.pollInterval = 3 * time.Second
	}

	t.wg.Go(t.loop)
	return t, nil
}

// subscribe subscribes from the bookmark, or to future events if no position
// has been recorded yet.
func (t *tailer) subscribe() error {
	var err error
	if t.bm.isEmpty() {
		t.subscription, err = win_eventlog.EvtSubscribe(t.logger, t.cfg.eventlogName, t.cfg.query)
	} else {
		t.subscription, err = win_eventlog.EvtSubscribeWithBookmark(t.logger, t.cfg.eventlogName, t.cfg.query, t.bm.handle)
	}
	return err
}

func (t *tailer) loop() {
	bo := backoff.New(t.ctx, restartBackoff)

	for bo.Ongoing() {
		// newTailer subscribes before starting the loop, so this only runs after
		// a subscription has failed.
		if t.subscription == 0 {
			if err := t.subscribe(); err != nil {
				t.logger.Error("error resubscribing to windows events", "err", err)
				bo.Wait()
				continue
			}
		}

		start := time.Now()
		t.tail()
		// Only short-lived subscriptions can cause a tight resubscribe loop, so a
		// subscription that outlived the maximum backoff resets it.
		if time.Since(start) >= restartBackoff.MaxBackoff {
			bo.Reset()
		}
		bo.Wait()
	}
}

// tail reads events from the current subscription until fetching fails or the
// tailer is stopped, then closes the subscription.
func (t *tailer) tail() {
	defer func() {
		_ = win_eventlog.Close([]win_eventlog.EvtHandle{t.subscription})
		t.subscription = 0
	}()

	for {
		events, handles, err := t.fetcher.FetchEvents(t.subscription, t.cfg.locale)
		if err == win_eventlog.ERROR_NO_MORE_ITEMS {
			select {
			case <-t.ctx.Done():
				return
			case <-time.After(t.cfg.pollInterval):
			}
			continue
		}
		if err != nil {
			t.logger.Error("error fetching events, resubscribing", "err", err)
			return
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
	br := labels.NewBuilder(labels.EmptyLabels())

	for _, event := range events {
		br.Reset(labels.EmptyLabels())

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
			br.Set(string(k), string(v))
		}

		// discover labels
		if channel := model.LabelValue(event.Channel); channel != "" && channel.IsValid() {
			br.Set("channel", event.Channel)
		}
		if computer := model.LabelValue(event.Computer); computer != "" && computer.IsValid() {
			br.Set("computer", event.Computer)
		}

		// apply relabelings.
		processed := labels.EmptyLabels()
		if relabel.ProcessBuilder(br, t.relabelConfig...) {
			processed = br.Labels()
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
