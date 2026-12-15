package sdjournal

import "errors"

// Well-known systemd journal field names.
const (
	// FieldMessage is the human-readable log line.
	FieldMessage = "MESSAGE"
	// FieldPriority is the syslog priority level (0-7).
	FieldPriority = "PRIORITY"
	// FieldSystemdUnit is the systemd unit that emitted the entry.
	FieldSystemdUnit = "_SYSTEMD_UNIT"
)

type Field struct {
	Name  string
	Value string
}

var ErrNoData = errors.New("no data")
