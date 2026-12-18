//go:build windows

// This code is adapted from loki/promtail. Last revision used to port changes to Alloy was v1.6.2-0.20231004111112-07cbef92268a.

package windowsevent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/natefinch/atomic"
	uberAtomic "go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/loki/source/windowsevent/win_eventlog"
)

type bookMark struct {
	handle win_eventlog.EvtHandle
	path   string
	buf    []byte

	bookmarkStr *uberAtomic.String

	logger *slog.Logger
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// newBookMark creates a new windows event bookmark.
// The bookmark is saved to path every syncPeriod until Stop is called.
func newBookMark(path string, logger *slog.Logger, syncPeriod time.Duration) (*bookMark, error) {
	handle, fileString, err := loadBookMark(path)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	b := &bookMark{
		handle: handle,
		path:   path,
		// 16kb buffer for rendering bookmark
		buf:         make([]byte, 16<<10),
		bookmarkStr: uberAtomic.NewString(fileString),
		logger:      logger,
		cancel:      cancel,
	}
	b.wg.Go(func() { b.run(ctx, syncPeriod) })
	return b, nil
}

// loadBookMark creates a bookmark handle from the file at path, creating an
// empty file if none exists.
func loadBookMark(path string) (win_eventlog.EvtHandle, string, error) {
	_, err := os.Stat(path)
	// creates a new bookmark file if none exists.
	if errors.Is(err, fs.ErrNotExist) {
		f, err := os.Create(path)
		if err != nil {
			return 0, "", err
		}
		defer f.Close()
		bm, err := win_eventlog.CreateBookmark("")
		if err != nil {
			return 0, "", err
		}
		return bm, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	// otherwise open the current one.
	file, err := os.OpenFile(path, os.O_RDWR, 0666)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	fileContent, err := io.ReadAll(file)
	if err != nil {
		return 0, "", err
	}
	fileString := string(fileContent)
	// load the current bookmark.
	bm, err := win_eventlog.CreateBookmark(fileString)
	if err != nil {
		// If we errored likely due to incorrect data then create a blank one
		bm, err = win_eventlog.CreateBookmark("")
		fileString = ""
		// This should never fail but just in case.
		if err != nil {
			return 0, "", err
		}
	}
	return bm, fileString, nil
}

func (b *bookMark) run(ctx context.Context, syncPeriod time.Duration) {
	ticker := time.NewTicker(syncPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			b.save()
		case <-ctx.Done():
			return
		}
	}
}

func (b *bookMark) update(event win_eventlog.EvtHandle) {
	newBookmark, err := win_eventlog.UpdateBookmark(b.handle, event, b.buf)
	if err != nil {
		b.logger.Error("error updating in-memory bookmark", "err", err)
		return
	}
	b.bookmarkStr.Store(newBookmark)
}

// isEmpty reports whether no position has been loaded or recorded yet.
func (b *bookMark) isEmpty() bool {
	return b.bookmarkStr.Load() == ""
}

// save Saves the bookmark at the current event position.
func (b *bookMark) save() {
	if err := atomic.WriteFile(b.path, bytes.NewReader([]byte(b.bookmarkStr.Load()))); err != nil {
		b.logger.Error("error saving bookmark", "err", err)
	}
}

// Stop saves the bookmark a final time and releases its handle.
func (b *bookMark) Stop() {
	b.cancel()
	b.wg.Wait()
	b.save()
	win_eventlog.Close([]win_eventlog.EvtHandle{b.handle})
}
