package util

import (
	"bytes"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRateLimitedLogger(t *testing.T) {
	type testCase struct {
		name string
		opts []RateLimitedLoggerOption
		log  func(logger *slog.Logger)
		want string
	}

	tests := []testCase{
		{
			name: "logs first record then one per default interval",
			log: func(logger *slog.Logger) {
				logger.Warn("first")
				logger.Warn("dropped")
				time.Sleep(10 * time.Second)
				logger.Warn("second")
			},
			want: "level=WARN msg=first\nlevel=WARN msg=second\n",
		},
		{
			name: "uses configured interval",
			opts: []RateLimitedLoggerOption{WithRateLimitInterval(time.Second)},
			log: func(logger *slog.Logger) {
				logger.Warn("first")
				time.Sleep(500 * time.Millisecond)
				logger.Warn("dropped")
				time.Sleep(500 * time.Millisecond)
				logger.Warn("second")
			},
			want: "level=WARN msg=first\nlevel=WARN msg=second\n",
		},
		{
			name: "does not limit records below min level",
			opts: []RateLimitedLoggerOption{WithRateLimitMinLevel(slog.LevelWarn)},
			log: func(logger *slog.Logger) {
				logger.Debug("first debug")
				logger.Debug("second debug")
				logger.Warn("first")
				logger.Warn("dropped")
			},
			want: "level=DEBUG msg=\"first debug\"\nlevel=DEBUG msg=\"second debug\"\nlevel=WARN msg=first\n",
		},
		{
			name: "shares limit with derived loggers",
			log: func(logger *slog.Logger) {
				logger.With("key", "value").Warn("first")
				logger.Warn("dropped")
			},
			want: "level=WARN msg=first key=value\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var buf bytes.Buffer
				logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
					Level: slog.LevelDebug,
					// Drop the time so the expected output only holds level, message and attributes.
					ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
						if a.Key == slog.TimeKey {
							return slog.Attr{}
						}
						return a
					},
				}))

				tt.log(NewRateLimitedLogger(logger, tt.opts...))
				require.Equal(t, tt.want, buf.String())
			})
		})
	}
}
