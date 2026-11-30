package tail

import (
	"time"
)

// Config holds configuration for tailing a file.
type Config struct {
	// Filename is the path to the file to tail.
	Filename string

	// MaxLineSize is the maximum size in bytes of a single emitted log line.
	// A line that grows beyond this limit before a newline is emitted in
	// maxLineSize chunks. Values less than or equal to zero disable the limit.
	MaxLineSize int

	// Offset is the byte offset in the file where tailing should start.
	// If 0, tailing starts from the beginning of the file.
	Offset int64

	// StartFromEnd will read from the end of the file if true and Offset is 0.
	StartFromEnd bool

	// Encoding used for file. If none is provided no encoding is used
	// and the file is assumed to be UTF-8.
	Encoding string

	// Compression used for file. Supported values are gz (gzip), z (zlib) and bz2 (bzip2).
	Compression string

	// WatcherConfig controls how the file system is polled for changes.
	WatcherConfig WatcherConfig
}

// WatcherConfig controls the polling behavior for detecting file system events.
type WatcherConfig struct {
	// MinPollFrequency and MaxPollFrequency specify the polling frequency range
	// for detecting file system events. The actual polling frequency will vary
	// within this range based on backoff behavior.
	MinPollFrequency, MaxPollFrequency time.Duration
}

// defaultWatcherConfig holds the default polling configuration used when
// WatcherConfig is not explicitly provided in Config.
var defaultWatcherConfig = WatcherConfig{
	MinPollFrequency: 250 * time.Millisecond,
	MaxPollFrequency: 250 * time.Millisecond,
}
