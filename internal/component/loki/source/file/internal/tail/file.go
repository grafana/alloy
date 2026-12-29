package tail

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/grafana/dskit/backoff"

	"github.com/grafana/alloy/internal/component/loki/source/file/internal/tail/fileext"
	"github.com/grafana/alloy/internal/util"
)

// NewFile creates a new File for the specified file path.
// It opens the file and seeks to the provided offset if one is specified.
// The returned File can be used to read lines from the file as they are appended.
// The caller is responsible for calling Close() when done to clean up resources.
func NewFile(logger *slog.Logger, cfg *Config) (*File, error) {
	f, err := fileext.OpenFile(cfg.Filename)
	if err != nil {
		return nil, err
	}

	encoding, err := getEncoding(cfg.Encoding)
	if err != nil {
		f.Close()
		return nil, err
	}

	if cfg.WatcherConfig == (WatcherConfig{}) {
		cfg.WatcherConfig = defaultWatcherConfig
	}

	sig, err := newSignatureFromFile(f)
	if err != nil {
		f.Close()
		return nil, err
	}

	offset, startFromEnd, err := startOffset(f, cfg)
	if err != nil {
		f.Close()
		return nil, err
	}

	reader, err := newReader(logger, f, offset, cfg.MaxLineSize, encoding, cfg.Compression, startFromEnd)
	if err != nil {
		f.Close()
		return nil, err
	}

	cfg.WatcherConfig.MinPollFrequency = min(cfg.WatcherConfig.MinPollFrequency, cfg.WatcherConfig.MaxPollFrequency)
	return &File{
		cfg:       cfg,
		logger:    logger,
		file:      f,
		reader:    reader,
		signature: sig,
	}, nil
}

// startOffset returns the offset to start reading f at and whether to start at its end instead.
func startOffset(f *os.File, cfg *Config) (int64, bool, error) {
	// Compressed files skip both checks. The offset counts decompressed bytes but the file size is in
	// compressed bytes, so comparing them says nothing. And a compressed file is read once and not
	// expected to grow, so starting at its end would skip all of it.
	if cfg.Compression != "" {
		return cfg.Offset, false, nil
	}

	fi, err := f.Stat()
	if err != nil {
		return 0, false, err
	}

	// The file is smaller than the offset, so it was truncated or replaced since it was read. Read it from the start.
	if cfg.Offset > fi.Size() {
		return 0, false, nil
	}

	return cfg.Offset, cfg.StartFromEnd, nil
}

// File represents a file being tailed. It provides methods to read lines
// from the file as they are appended, handling file events such as truncation,
// deletion, and modification.
//
// File is not safe for concurrent use: Next, Flush, Wait, and Close must all be
// called from a single goroutine. Cancellation is driven through the context
// passed to Wait rather than by closing the file from another goroutine.
type File struct {
	cfg    *Config
	logger *slog.Logger

	file      *os.File
	reader    *reader
	signature *signature

	// bufferedLines stores lines that were read from an old file handle before
	// it was closed during file rotation.
	bufferedLines []bufferedLine
	// bufferedOffset is the offset where bufferedLines[0] starts.
	bufferedOffset int64
}

// Next returns the next available line from the file.
// When no complete line is available it returns io.EOF. On io.EOF the caller
// should call Wait to block until more data is available and then call Next
// again, or call Flush to read any remaining partial line. Any other error
// indicates an unrecoverable read or decode failure.
func (f *File) Next() (*Line, error) {
	// If we have buffered lines from a previous file rotation, return them first.
	// These are lines that were read from the old file handle before it was closed,
	// ensuring we don't lose any data during file rotation.
	if len(f.bufferedLines) > 0 {
		buffered := f.bufferedLines[0]
		f.bufferedLines = f.bufferedLines[1:]
		f.bufferedOffset = buffered.offset
		return &buffered.line, nil
	}

	text, err := f.reader.next()
	if err != nil {
		return nil, err
	}

	return f.makeLine(text), nil
}

// Flush returns any remaining data at the end of the file not
// terminated by a newline. It returns io.EOF if there is nothing left.
func (f *File) Flush() (*Line, error) {
	text, err := f.reader.flush()
	if err != nil {
		return nil, err
	}
	return f.makeLine(text), nil
}

func (f *File) makeLine(text string) *Line {
	// Recompute signature if we've crossed a threshold and haven't reached it yet.
	// This progressively builds a more complete signature as the file grows.
	if f.signature.shouldRecompute(f.reader.position()) {
		sig, err := newSignatureFromFile(f.file)
		// The line is already consumed, so failing here would drop it. Keep the previous signature instead.
		if err != nil {
			f.logger.Debug("failed to recompute file signature, keeping the previous one", "err", err)
		} else {
			f.signature = sig
		}
	}

	return &Line{
		Text: text,
		Time: time.Now(),
	}
}

// Offset returns the byte offset after the last line returned by Next or Flush.
func (f *File) Offset() int64 {
	if len(f.bufferedLines) > 0 {
		return f.bufferedOffset
	}
	return f.reader.position()
}

// Size returns the current size of the file in bytes.
func (f *File) Size() (int64, error) {
	fi, err := f.file.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// Close closes the underlying file and releases its resources.
func (f *File) Close() error {
	return f.file.Close()
}

// Wait blocks until a file event is detected (modification, truncation, or deletion).
// It returns once the caller should resume calling Next, or an error if ctx is canceled
// or the wait fails.
func (f *File) Wait(ctx context.Context) error {
	event := blockUntilEventWithNulEOF(ctx, f.file, f.reader.consumed(), f.reader.nulEOF, len(f.reader.nl), f.cfg)
	switch event {
	case eventModified:
		f.logger.Debug("file modified")
		return nil
	case eventTruncated:
		f.logger.Debug("file truncated")
		return f.handleTruncation()
	case eventDeleted:
		f.logger.Debug("file deleted")
		// If a file is deleted we want to make sure we drain what's remaining in the open file.
		f.drain()
		// If we have any buffered lines after drain we can return here to make sure they are consumed and
		// we are not blocking on reopening the new file.
		if len(f.bufferedLines) > 0 {
			f.logger.Debug("finish reading deleted file before reopen")
			return nil
		}
		// The file was deleted or renamed. reopen waits until a file exists at the path
		// again and can be read, or until ctx is canceled when the target is removed.
		return f.reopen(ctx)
	default:
		return ctx.Err()
	}
}

// handleTruncation resets tailing to the start of the file after an in-place
// truncate.
func (f *File) handleTruncation() error {
	sig, err := newSignatureFromFile(f.file)
	if err != nil {
		return err
	}

	f.signature = sig
	return f.reader.reset(f.file, 0)
}

// drain reads all remaining complete lines from the current file handle and stores
// them in bufferedLines. This is called when a file deletion/rotation is detected
// to ensure we don't lose any data from the old file before switching to the new one.
// drain is best effort and will stop if it encounters any errors.
func (f *File) drain() {
	f.bufferedOffset = f.reader.position()
	for {
		text, err := f.reader.next()
		if err != nil {
			if text != "" {
				f.bufferedLines = append(f.bufferedLines, bufferedLine{
					line: Line{
						Text: text,
						Time: time.Now(),
					},
					offset: f.reader.position(),
				})
			}

			// flush any remaining data in buffer
			text, _ = f.reader.flush()
			if text != "" {
				f.bufferedLines = append(f.bufferedLines, bufferedLine{
					line: Line{
						Text: text,
						Time: time.Now(),
					},
					offset: f.reader.position(),
				})
			}

			return
		}
		f.bufferedLines = append(f.bufferedLines, bufferedLine{
			line: Line{
				Text: text,
				Time: time.Now(),
			},
			offset: f.reader.position(),
		})
	}
}

// reopen closes the current file handle and opens a new one at the same path after
// a delete, rename, or pending-delete event. It retries until the new file is opened
// or ctx is canceled.
func (f *File) reopen(ctx context.Context) error {
	_ = f.file.Close()
	logger := util.NewRateLimitedLogger(f.logger, util.WithRateLimitMinLevel(slog.LevelWarn))

	backoff := backoff.New(ctx, backoff.Config{
		MinBackoff: f.cfg.WatcherConfig.MinPollFrequency,
		MaxBackoff: f.cfg.WatcherConfig.MaxPollFrequency,
	})

	for backoff.Ongoing() {
		file, err := fileext.OpenFile(f.cfg.Filename)
		if os.IsNotExist(err) {
			logger.Debug("waiting for file to appear")
			backoff.Wait()
			continue
		}

		if err != nil {
			logger.Warn("failed to open file", "err", err)
			backoff.Wait()
			continue
		}

		// File exists and is opened, get information about it.
		nf, err := file.Stat()
		if err != nil {
			_ = file.Close()
			logger.Warn("failed to stat file", "err", err)
			backoff.Wait()
			continue
		}

		sig, err := newSignatureFromFile(file)
		if err != nil {
			_ = file.Close()
			logger.Warn("failed to read file signature", "err", err)
			backoff.Wait()
			continue
		}

		// A file recreated at this path starts from the beginning, unless its signature
		// matches the previous file's. Atomic rename-over (for example mv tempfile) is
		// reported as a delete, so a matching signature is treated as the same file and
		// resumes at the previous offset.
		offset := int64(0)
		if f.signature.equal(sig) {
			offset = min(f.reader.position(), nf.Size())
		}

		if err := f.reader.reset(file, offset); err != nil {
			_ = file.Close()
			logger.Warn("failed to reset reader", "err", err)
			backoff.Wait()
			continue
		}

		f.file = file
		f.signature = sig

		logger.Debug("reopened file")
		return nil
	}

	return backoff.Err()
}
