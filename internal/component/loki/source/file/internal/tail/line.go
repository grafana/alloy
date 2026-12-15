package tail

import "time"

// Line represents a single line read from a tailed file.
type Line struct {
	// Text is the content of the line, with line endings stripped.
	Text string
	// Time is the timestamp when the line was read from the file.
	Time time.Time
}

// bufferedLine is a line read by drain and the byte offset after it in the file.
type bufferedLine struct {
	line   Line
	offset int64
}
