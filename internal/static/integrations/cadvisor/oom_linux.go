//go:build linux

package cadvisor

import (
	"errors"
	"log/slog"
	"sync"

	"go.uber.org/atomic"
	"golang.org/x/sys/unix"
)

const (
	kmsgPath    = "/dev/kmsg"
	kmsgBufSize = 8192
	kmsgStopMsg = "stopped reading /dev/kmsg for OOM detection"
)

// startOOMWatcher reads OOM kill messages from /dev/kmsg until the returned stop
// function is called. It is best-effort: if /dev/kmsg cannot be opened, it logs a
// warning and leaves container_oom_events_total at 0.
func startOOMWatcher(logger *slog.Logger, tracker *oomTracker) func() {
	kmsgFd, err := unix.Open(kmsgPath, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		logger.Warn("could not open /dev/kmsg for OOM detection, container_oom_events_total will remain 0", "err", err)
		return func() {}
	}
	return startKmsgWatcher(logger, kmsgFd, tracker)
}

func startKmsgWatcher(logger *slog.Logger, kmsgFd int, tracker *oomTracker) func() {
	var wakeFds [2]int
	if err := unix.Pipe2(wakeFds[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		_ = unix.Close(kmsgFd)
		logger.Warn("could not create wakeup pipe for OOM watcher, container_oom_events_total will remain 0", "err", err)
		return func() {}
	}

	wakeR, wakeW := wakeFds[0], wakeFds[1]
	var stopping atomic.Bool
	done := make(chan struct{})

	go watchKmsg(logger, kmsgFd, wakeR, &stopping, done, tracker)

	var once sync.Once
	return func() {
		once.Do(func() {
			stopping.Store(true)
			_ = unix.Close(wakeW)
			<-done
		})
	}
}

func watchKmsg(logger *slog.Logger, kmsgFd, wakeFd int, stopping *atomic.Bool, done chan struct{}, tracker *oomTracker) {
	defer close(done)
	defer func() { _ = unix.Close(kmsgFd) }()
	defer func() { _ = unix.Close(wakeFd) }()

	var parser oomParser
	buf := make([]byte, kmsgBufSize)
	pollFds := []unix.PollFd{
		{Fd: int32(kmsgFd), Events: unix.POLLIN},
		{Fd: int32(wakeFd), Events: unix.POLLIN},
	}

	for {
		if stopping.Load() {
			return
		}
		pollFds[0].Revents = 0
		pollFds[1].Revents = 0

		_, err := unix.Poll(pollFds, -1)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			logger.Warn(kmsgStopMsg, "err", err)
			return
		}
		if pollFds[1].Revents != 0 || stopping.Load() {
			return
		}
		if pollFds[0].Revents&unix.POLLNVAL != 0 {
			logger.Warn(kmsgStopMsg, "err", unix.EBADF)
			return
		}
		if pollFds[0].Revents == 0 {
			continue
		}

		for !stopping.Load() {
			n, err := unix.Read(kmsgFd, buf)
			if err != nil {
				if errors.Is(err, unix.EPIPE) || errors.Is(err, unix.EINTR) {
					// EPIPE indicates a kernel ring buffer overrun; keep reading from the oldest available record.
					continue
				}
				if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
					break
				}
				logger.Warn(kmsgStopMsg, "err", err)
				return
			}
			if n == 0 {
				logger.Warn(kmsgStopMsg, "err", "unexpected EOF")
				return
			}
			msg, ok := extractKmsgMessage(buf[:n])
			if !ok {
				continue
			}
			if name, matched := parser.parseLine(msg); matched {
				tracker.record(name)
			}
		}
	}
}
