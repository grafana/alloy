package vault

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Test_ticker_KeepsChannel checks that a channel which was retrieved while the
// ticker was disabled receives ticks once it's enabled. The tokenManager may
// already be waiting on it when reread_frequency changes.
func Test_ticker_KeepsChannel(t *testing.T) {
	requireNoTick := func(ch <-chan time.Time) {
		select {
		case <-ch:
			require.Fail(t, "disabled ticker ticked")
		case <-time.After(50 * time.Millisecond):
		}
	}

	tick := newTicker(0)
	defer tick.Stop()
	ch := tick.Chan()
	requireNoTick(ch)

	tick.Reset(10 * time.Millisecond)
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		require.Fail(t, "ticker did not tick after it was enabled")
	}

	tick.Reset(0)
	requireNoTick(ch)
}
