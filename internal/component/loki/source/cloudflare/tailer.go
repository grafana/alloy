package cloudflare

// This code is copied from Promtail (a1c1152b79547a133cc7be520a0b2e6db8b84868).
// The cloudflaretarget package is used to configure and run a target that can
// read from the Cloudflare Logpull API and forward entries to other loki
// components.

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/grafana/cloudflare-go"
	"github.com/grafana/dskit/backoff"
	"github.com/grafana/dskit/concurrency"
	"github.com/grafana/dskit/multierror"
	"github.com/grafana/jsonparser"
	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/loki/source/internal/positions"
)

// The minimum window size is 1 minute.
const minDelay = time.Minute

// retryWindowDelay is how long the tailer waits before retrying a pull window
// that failed all of its retries.
const retryWindowDelay = 30 * time.Second

var cloudflareTooEarlyError = regexp.MustCompile(`too early: logs older than \S+ are not available`)

var defaultBackoff = backoff.Config{
	MinBackoff: 1 * time.Second,
	MaxBackoff: 10 * time.Second,
	MaxRetries: 5,
}

// tailerConfig defines how to connect to Cloudflare's Logpull API.
type tailerConfig struct {
	APIToken         string
	ZoneID           string
	APIURL           string
	Labels           model.LabelSet
	Workers          int
	PullRange        model.Duration
	FieldsType       FieldsType
	AdditionalFields []string
	Backoff          backoff.Config
}

// tailer is responsible to pull log messages from cloudflare using Logpull API.
type tailer struct {
	logger    *slog.Logger
	handler   loki.LogsReceiver
	positions positions.Positions
	config    *tailerConfig
	metrics   *metrics

	client  Client
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	to      time.Time // the end of the next pull interval
	running *atomic.Bool
	err     atomic.String
}

// newTailer creates and runs a Cloudflare target.
func newTailer(metrics *metrics, logger *slog.Logger, handler loki.LogsReceiver, position positions.Positions, config *tailerConfig) (*tailer, error) {
	fields, err := fieldsForType(config.FieldsType, config.AdditionalFields)
	if err != nil {
		return nil, err
	}
	client, err := getClient(config.APIURL, config.APIToken, config.ZoneID, fields)
	if err != nil {
		return nil, err
	}
	pos, err := position.Get(positions.CursorKey(config.ZoneID), config.Labels.String())
	if err != nil {
		return nil, err
	}
	to := time.Now()
	if pos != 0 {
		to = time.Unix(0, pos)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &tailer{
		logger:    logger,
		handler:   handler,
		positions: position,
		config:    config,
		metrics:   metrics,

		ctx:     ctx,
		cancel:  cancel,
		client:  client,
		to:      to,
		running: atomic.NewBool(false),
	}

	t.start()

	return t, nil
}

func (t *tailer) start() {
	t.running.Store(true)

	t.wg.Go(func() {
		defer t.running.Store(false)

		for t.ctx.Err() == nil {
			end := t.to
			maxEnd := time.Now().Add(-minDelay)
			if end.After(maxEnd) {
				end = maxEnd
			}
			start := end.Add(-time.Duration(t.config.PullRange))
			requests := splitRequests(start, end, t.config.Workers)
			// Use background context for workers as we don't want to cancel halfway through.
			// Each worker has its own retry logic.
			if err := concurrency.ForEachJob(context.Background(), len(requests), t.config.Workers, func(ctx context.Context, idx int) error {
				request := requests[idx]
				return t.pull(ctx, request.start, request.end)
			}); err != nil {
				// Do not stop the target for good when a window fails all of its retries.
				// Keep it running and retry the same window after a delay so that a
				// transient error does not silently halt ingestion.
				t.logger.Error("failed to pull logs, retrying window", "err", err, "start", start, "end", end)
				t.err.Store(err.Error())
				select {
				case <-time.After(retryWindowDelay):
				case <-t.ctx.Done():
				}
				continue
			}
			t.err.Store("")

			// Sets current timestamp metrics, move to the next interval and saves the position.
			t.metrics.LastEnd.Set(float64(end.UnixNano()) / 1e9)
			t.to = end.Add(time.Duration(t.config.PullRange))
			t.positions.Put(positions.CursorKey(t.config.ZoneID), t.config.Labels.String(), t.to.UnixNano())

			// If the next window can be fetched do it, if not sleep for a while.
			// This is because Cloudflare logs should never be pulled between now-1m and now.
			diff := t.to.Sub(time.Now().Add(-minDelay))
			if diff > 0 {
				select {
				case <-time.After(diff):
				case <-t.ctx.Done():
				}
			}
		}
	})
}

// pull pulls logs from cloudflare for a given time range.
// It will retry on errors.
func (t *tailer) pull(ctx context.Context, start, end time.Time) error {
	var (
		backoff = backoff.New(ctx, t.config.Backoff)
		errs    = multierror.New()
		it      cloudflare.LogpullReceivedIterator
		err     error
	)

	for backoff.Ongoing() {
		it, err = t.client.LogpullReceived(ctx, start, end)
		if err != nil && cloudflareTooEarlyError.MatchString(err.Error()) {
			t.logger.Warn("failed iterating over logs, out of cloudflare range, not retrying", "err", err, "start", start, "end", end, "retries", backoff.NumRetries())
			return nil
		} else if err != nil {
			if it != nil {
				it.Close()
			}
			errs.Add(err)
			backoff.Wait()
			continue
		}
		if err := func() error {
			defer it.Close()
			var lineRead int64
			for it.Next() {
				line := it.Line()
				ts, err := jsonparser.GetInt(line, "EdgeStartTimestamp")
				if err != nil {
					ts = time.Now().UnixNano()
				}

				// TODO(kalleep): pretty sure we don't have to clone here.
				t.handler.Chan() <- loki.NewEntry(t.config.Labels.Clone(), push.Entry{
					Timestamp: time.Unix(0, ts),
					Line:      string(line),
				})

				lineRead++
				t.metrics.Entries.Inc()
			}
			if it.Err() != nil {
				t.logger.Warn("failed iterating over logs", "err", it.Err(), "start", start, "end", end, "retries", backoff.NumRetries(), "lineRead", lineRead)
				return it.Err()
			}
			return nil
		}(); err != nil {
			errs.Add(err)
			backoff.Wait()
			continue
		}
		return nil
	}
	return errs.Err()
}

// stop shuts down the target.
func (t *tailer) stop() {
	t.cancel()
	t.wg.Wait()
}

// ready reports whether the target is ready.
func (t *tailer) ready() bool {
	return t.running.Load()
}

// details returns debug details about the Cloudflare target.
func (t *tailer) details() map[string]string {
	fields, _ := fieldsForType(t.config.FieldsType, t.config.AdditionalFields)
	var errMsg string
	errMsg = t.err.Load()
	return map[string]string{
		"zone_id":        t.config.ZoneID,
		"error":          errMsg,
		"position":       t.positions.GetString(positions.CursorKey(t.config.ZoneID), t.config.Labels.String()),
		"last_timestamp": t.to.String(),
		"fields":         strings.Join(fields, ","),
	}
}

type pullRequest struct {
	start time.Time
	end   time.Time
}

func splitRequests(start, end time.Time, workers int) []pullRequest {
	perWorker := end.Sub(start) / time.Duration(workers)
	var requests []pullRequest
	for i := range workers {
		r := pullRequest{
			start: start.Add(time.Duration(i) * perWorker),
			end:   start.Add(time.Duration(i+1) * perWorker),
		}
		// If the last worker is smaller than the others, we need to make sure it gets the last chunk.
		if i == workers-1 && r.end != end {
			r.end = end
		}
		requests = append(requests, r)
	}
	return requests
}
