// Package dbo11y holds database observability code shared by Alloy's
// database_observability components and OpenTelemetry Collector receivers.
// It must not import the root Alloy module or Loki.
package database_observability

import (
	"fmt"
	"time"
)

const (
	JobName = "integrations/db-o11y"

	// EmitInterval is the minimum time between repeated emissions for the same
	// database object log lines, regardless of the configured collection interval.
	EmitInterval = 30 * time.Minute
)

// Level is the level written into a record's line.
type Level string

const (
	LevelDebug Level = "debug"
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// Record is one db-o11y log line, before any destination-specific labels.
type Record struct {
	Op        string
	Level     Level
	Line      string // logfmt payload, without the level
	Timestamp time.Time
}

// Body returns the line as it's written to the destination: level="<level>" <line>.
func (r Record) Body() string {
	return fmt.Sprintf(`level=%q %s`, r.Level, r.Line)
}
