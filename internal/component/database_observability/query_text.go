package database_observability

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxQueryTextLogBytes is the most a query text may take up, once quoted
	// for a logfmt line, in a query_association entry. Grafana Cloud Loki
	// rejects entries over 262144 bytes, and a rejected entry is dropped with
	// its query, so this leaves room for the other fields.
	MaxQueryTextLogBytes = 128 * 1024

	queryTextTruncationMarker = "..."

	// TruncatedFieldSuffix is appended to the name of a logfmt field to name the
	// flag set to "true" when Alloy cut that field's text, so a consumer can tell
	// it from text the database cut itself.
	TruncatedFieldSuffix = "_truncated"

	// OriginalBytesFieldSuffix is appended to the name of a logfmt field to name
	// the field holding the size, in bytes, the text had before Alloy cut it.
	OriginalBytesFieldSuffix = "_original_bytes"
)

// TruncateQueryText shortens text so that its %q-quoted form is at most
// maxQuotedBytes, ending it with "..." when anything was cut. "..." is the
// marker a text cut at the database already ends in, which the Postgres explain
// plan collector reads as a truncated query and the table-name tokenizers trim.
// It cuts on a character boundary, and counts the quoted size because quoting
// expands control and non-printable characters. Text that already fits is
// returned unchanged. A limit too small for the marker yields "".
func TruncateQueryText(text string, maxQuotedBytes int) string {
	// Quoting never shrinks text, so a text longer than the budget needs
	// cutting without looking at its content, and a short one can skip the scan.
	if len(text) <= maxQuotedBytes && quotedLen(text) <= maxQuotedBytes {
		return text
	}

	budget := maxQuotedBytes - len(queryTextTruncationMarker)
	if budget < 0 {
		return ""
	}
	size := 0
	for i := 0; i < len(text); {
		_, width := utf8.DecodeRuneInString(text[i:])
		runeSize := quotedLen(text[i : i+width])
		if size+runeSize > budget {
			return text[:i] + queryTextTruncationMarker
		}
		size += runeSize
		i += width
	}
	return text
}

// QueryTextLogField renders text as a logfmt field. Text that had to be cut is
// written, cut, under name and followed by a name+"_truncated" flag set to
// "true" and a name+"_original_bytes" field with its size before the cut, so a
// consumer knows Alloy shortened it and by how much. Text that fits has neither.
func QueryTextLogField(name, text string) string {
	truncated := TruncateQueryText(text, MaxQueryTextLogBytes)
	if truncated == text {
		return fmt.Sprintf("%s=%q", name, text)
	}
	return fmt.Sprintf(`%s=%q %s%s="true" %s%s="%d"`, name, truncated, name, TruncatedFieldSuffix, name, OriginalBytesFieldSuffix, len(text))
}

// quotedLen is the length of s as written by %q, without its surrounding quotes.
func quotedLen(s string) int {
	if !strings.ContainsFunc(s, needsEscape) {
		return len(s)
	}
	return len(strconv.Quote(s)) - 2
}

func needsEscape(r rune) bool {
	return r == '"' || r == '\\' || r < ' ' || r == 0x7f || r == utf8.RuneError || !strconv.IsPrint(r)
}
