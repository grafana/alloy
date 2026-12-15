package util

import (
	"context"
	"log/slog"
	"time"

	"golang.org/x/time/rate"
)

const defaultRateLimitInterval = 10 * time.Second

type rateLimitedLoggerOptions struct {
	interval time.Duration
	minLevel slog.Level
}

// RateLimitedLoggerOption configures a logger created by NewRateLimitedLogger.
type RateLimitedLoggerOption func(*rateLimitedLoggerOptions)

// WithRateLimitInterval sets the minimum time between two logged records. Defaults to 10 seconds.
func WithRateLimitInterval(interval time.Duration) RateLimitedLoggerOption {
	return func(o *rateLimitedLoggerOptions) {
		o.interval = interval
	}
}

// WithRateLimitMinLevel only rate limits records at or above level, records below it
// are always logged. Defaults to rate limiting all records.
func WithRateLimitMinLevel(level slog.Level) RateLimitedLoggerOption {
	return func(o *rateLimitedLoggerOptions) {
		o.minLevel = level
	}
}

// NewRateLimitedLogger returns a logger that logs the first record, then at most
// one record per interval. Loggers derived from it with With or WithGroup share
// the same limit.
func NewRateLimitedLogger(logger *slog.Logger, opts ...RateLimitedLoggerOption) *slog.Logger {
	o := rateLimitedLoggerOptions{
		interval: defaultRateLimitInterval,
		minLevel: slog.LevelDebug,
	}
	for _, opt := range opts {
		opt(&o)
	}

	return slog.New(&rateLimitedHandler{
		next:     logger.Handler(),
		minLevel: o.minLevel,
		limiter:  rate.NewLimiter(rate.Every(o.interval), 1),
	})
}

type rateLimitedHandler struct {
	next     slog.Handler
	minLevel slog.Level
	limiter  *rate.Limiter
}

func (h *rateLimitedHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *rateLimitedHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level < h.minLevel {
		return h.next.Handle(ctx, r)
	}
	if !h.limiter.Allow() {
		return nil
	}
	return h.next.Handle(ctx, r)
}

func (h *rateLimitedHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &rateLimitedHandler{next: h.next.WithAttrs(attrs), minLevel: h.minLevel, limiter: h.limiter}
}

func (h *rateLimitedHandler) WithGroup(name string) slog.Handler {
	return &rateLimitedHandler{next: h.next.WithGroup(name), minLevel: h.minLevel, limiter: h.limiter}
}
