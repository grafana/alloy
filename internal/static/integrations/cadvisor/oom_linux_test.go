//go:build linux

package cadvisor

import (
	"testing"
	"time"

	"github.com/grafana/alloy/internal/util"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestStartKmsgWatcher_ReadsOOMAndStopsCleanly(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	require.NoError(t, err)
	defer func() { _ = unix.Close(fds[1]) }()

	tracker := newOOMTracker()
	stop := startKmsgWatcher(util.TestAlloyLogger(t).Slog(), fds[0], tracker)

	records := []string{
		"6,100,1000,-;stress invoked oom-killer: gfp_mask=0xcc0(GFP_KERNEL), order=0, oom_score_adj=0\n",
		"4,101,1001,-;oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=docker-1.scope,mems_allowed=0,oom_memcg=/system.slice/docker-1.scope,task_memcg=/system.slice/docker-1.scope,task=stress,pid=42,uid=0\n",
		"3,102,1002,-;Out of memory: Killed process 42 (stress) total-vm:100kB\n",
	}
	for _, rec := range records {
		_, err := unix.Write(fds[1], []byte(rec))
		require.NoError(t, err)
	}

	require.Eventually(t, func() bool {
		return tracker.count("/system.slice/docker-1.scope") == 1
	}, 2*time.Second, 10*time.Millisecond)

	// Calling stop multiple times must return promptly without blocking on a quiet reader.
	done := make(chan struct{})
	go func() {
		stop()
		stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("startKmsgWatcher stop blocked waiting for reader")
	}
}
