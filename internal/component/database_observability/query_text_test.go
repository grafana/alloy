package database_observability

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestTruncateQueryText(t *testing.T) {
	t.Run("text that fits is returned unchanged, including at exactly the limit", func(t *testing.T) {
		text := strings.Repeat("a", 100)

		require.Equal(t, text, TruncateQueryText(text, 100))
		require.Equal(t, "SELECT 1", TruncateQueryText("SELECT 1", 100))
	})

	t.Run("text whose quoted form is over the limit is cut even though the text itself fits", func(t *testing.T) {
		text := strings.Repeat("\n", 60) // 60 bytes, 120 once quoted

		require.Equal(t, strings.Repeat("\n", 48)+"...", TruncateQueryText(text, 100))
	})

	t.Run("a limit too small for the marker gives an empty text", func(t *testing.T) {
		require.Equal(t, "", TruncateQueryText("abcdef", 2))
	})

	t.Run("plain text over the limit is cut so that it and the marker take exactly the limit", func(t *testing.T) {
		text := strings.Repeat("a", 200)

		require.Equal(t, strings.Repeat("a", 97)+"...", TruncateQueryText(text, 100))
	})

	t.Run("characters that quoting expands count for their quoted size", func(t *testing.T) {
		// Each newline and quote is two bytes once written with %q.
		text := strings.Repeat("\n\"", 100)

		got := TruncateQueryText(text, 100)

		require.Equal(t, strings.Repeat("\n\"", 24)+"...", got)
		require.LessOrEqual(t, len(strconv.Quote(got))-2, 100)
	})

	t.Run("a multi-byte character is never split", func(t *testing.T) {
		text := strings.Repeat("é", 100) // two bytes each

		got := TruncateQueryText(text, 51)

		require.True(t, utf8.ValidString(got))
		require.Equal(t, strings.Repeat("é", 24)+"...", got)
	})

	t.Run("an invalid byte counts as the four bytes it is written with", func(t *testing.T) {
		text := strings.Repeat("\xff", 100)

		got := TruncateQueryText(text, 43)

		require.Equal(t, strings.Repeat("\xff", 10)+"...", got)
	})

	t.Run("the quoted result never exceeds the limit for mixed content", func(t *testing.T) {
		text := strings.Repeat("SELECT \"é\"\n\x00\xff, ", 8000)

		got := TruncateQueryText(text, MaxQueryTextLogBytes)

		require.True(t, strings.HasSuffix(got, "..."))
		require.LessOrEqual(t, len(strconv.Quote(got))-2, MaxQueryTextLogBytes)
		require.True(t, strings.HasPrefix(text, strings.TrimSuffix(got, "...")))
	})
}

func TestQueryTextLogField(t *testing.T) {
	t.Run("text that fits is written without a flag", func(t *testing.T) {
		require.Equal(t, `querytext="SELECT \"a\" FROM t"`, QueryTextLogField("querytext", `SELECT "a" FROM t`))
	})

	t.Run("text that was cut is followed by a truncated flag", func(t *testing.T) {
		got := QueryTextLogField("digest_text", strings.Repeat("a", MaxQueryTextLogBytes+1))
		require.Equal(t, `digest_text="`+strings.Repeat("a", MaxQueryTextLogBytes-3)+`..." digest_text_truncated="true" digest_text_original_bytes="`+strconv.Itoa(MaxQueryTextLogBytes+1)+`"`, got)
	})
}
