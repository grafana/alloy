package tail

import (
	"context"
	"os"
	"runtime"

	"github.com/grafana/dskit/backoff"

	"github.com/grafana/alloy/internal/component/loki/source/file/internal/tail/fileext"
)

// event represents a file system event detected during polling.
type event int

const (
	eventCanceled  event = iota // context was canceled
	eventTruncated              // file was truncated (size decreased)
	eventModified               // file was modified (size increased or modification time changed)
	eventDeleted                // file was deleted, moved, or renamed
)

// blockUntilEvent blocks until it detects a file system event for the given file or the context is canceled.
// It polls the file system to detect modifications, truncations, deletions, or renames.
// prevSize is the number of bytes already read from the file. A smaller file means it was
// truncated, a larger one means new data was written.
// Returns the detected event type, or eventCanceled if the context is canceled.
func blockUntilEvent(ctx context.Context, f *os.File, prevSize int64, cfg *Config) event {
	return blockUntilEventWithNulEOF(ctx, f, prevSize, 0, 1, cfg)
}

func blockUntilEventWithNulEOF(ctx context.Context, f *os.File, prevSize, nulEOF int64, unitSize int, cfg *Config) event {
	// NOTE: it is important that we stat the open file here. Later we do os.Stat(cfg.Filename)
	// and use os.IsSameFile to detect if file was rotated.
	origFi, err := f.Stat()
	if err != nil {
		// Directory permissions don't apply to an open file, so this only fails when the handle
		// itself is broken. Treat it as a delete so the file is reopened.
		return eventDeleted
	}

	backoff := backoff.New(ctx, backoff.Config{
		MinBackoff: cfg.WatcherConfig.MinPollFrequency,
		MaxBackoff: cfg.WatcherConfig.MaxPollFrequency,
	})

	prevModTime := origFi.ModTime()

	for backoff.Ongoing() {
		deletePending, err := fileext.IsDeletePending(f)

		// DeletePending is a windows state where the file has been queued
		// for delete but won't actually get deleted until all handles are
		// closed. It's a variation on the NotifyDeleted call below.
		//
		// IsDeletePending may fail in cases where the file handle becomes
		// invalid, so we treat a failed call the same as a pending delete.
		if err != nil || deletePending {
			return eventDeleted
		}

		fi, err := os.Stat(cfg.Filename)
		if err != nil {
			// Windows cannot delete a file if a handle is still open (tail keeps one open)
			// so it gives access denied to anything trying to read it until all handles are released.
			if os.IsNotExist(err) || (runtime.GOOS == "windows" && os.IsPermission(err)) {
				// File does not exist (has been deleted).
				return eventDeleted
			}
			// The path can be unreachable for a while, e.g. when directory access is lost.
			// Rotation can't be detected without it, but the open file can still be checked
			// for truncation and new data.
			fi, err = f.Stat()
			if err != nil {
				return eventDeleted
			}
		}

		// File got moved/renamed?
		if !os.SameFile(origFi, fi) {
			return eventDeleted
		}

		// File got truncated?
		currentSize := fi.Size()
		if prevSize > 0 && prevSize > currentSize {
			return eventTruncated
		}

		if nulEOF > prevSize {
			// File grew beyond the pre-extended NUL region, or non-NUL data was
			// written in place at prevSize.
			if nulEOF < currentSize || (currentSize > prevSize && hasNonNulAt(f, prevSize, unitSize)) {
				return eventModified
			}
		} else if prevSize < currentSize {
			// File got bigger?
			return eventModified
		}

		// File was appended to (changed)?
		if fi.ModTime() != prevModTime {
			return eventModified
		}

		// File hasn't changed so wait until next retry.
		backoff.Wait()
	}

	return eventCanceled
}

func hasNonNulAt(f *os.File, offset int64, unitSize int) bool {
	if unitSize <= 0 {
		unitSize = 1
	}
	var stackBuf [4]byte
	buf := stackBuf[:unitSize]
	if unitSize > len(stackBuf) {
		buf = make([]byte, unitSize)
	}
	n, _ := f.ReadAt(buf, offset)
	return n > 0 && !isAllZero(buf[:n])
}
