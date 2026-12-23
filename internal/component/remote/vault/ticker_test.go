package vault

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Test_ticker_ResetWhileWaiting checks that a goroutine which is already
// waiting for a tick notices that a disabled ticker was enabled.
func Test_ticker_ResetWhileWaiting(t *testing.T) {
	tick := newTicker(0)
	defer tick.Stop()

	waiting, ticked := make(chan struct{}), make(chan struct{})
	go func() {
		ch := tick.Chan()
		close(waiting)
		<-ch
		close(ticked)
	}()
	<-waiting

	select {
	case <-ticked:
		require.Fail(t, "disabled ticker ticked")
	case <-time.After(50 * time.Millisecond):
	}

	tick.Reset(10 * time.Millisecond)
	select {
	case <-ticked:
	case <-time.After(5 * time.Second):
		require.Fail(t, "ticker did not tick after it was enabled")
	}

	tick.Reset(0)
	select {
	case <-tick.Chan():
		require.Fail(t, "ticker ticked after it was disabled")
	case <-time.After(50 * time.Millisecond):
	}
}
