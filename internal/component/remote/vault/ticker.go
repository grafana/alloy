package vault

import (
	"time"
)

// ticker is a wrapper around time.Ticker which allows the tick time to be 0,
// which disables it. The channel returned by Chan never changes, so Reset may be
// called while another goroutine is waiting for a tick.
type ticker struct {
	inner *time.Ticker
}

func newTicker(d time.Duration) *ticker {
	t := &ticker{inner: time.NewTicker(time.Hour)}
	t.Reset(d)
	return t
}

func (t *ticker) Chan() <-chan time.Time { return t.inner.C }

func (t *ticker) Reset(d time.Duration) {
	if d == 0 {
		t.Stop()
		return
	}
	t.inner.Reset(d)
}

func (t *ticker) Stop() { t.inner.Stop() }
