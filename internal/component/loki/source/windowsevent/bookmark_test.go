//go:build windows

package windowsevent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/runtime/logging"
)

func TestNewBookMarkKeepsSavedPosition(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "bookmark.xml")
	// As UpdateBookmark renders it: the UTF-16 terminator ends up in the file, and stringPointer drops it again.
	saved := "<BookmarkList>\r\n  <Bookmark Channel='Application' RecordId='1' IsCurrent='true'/>\r\n</BookmarkList>\x00"
	require.NoError(t, os.WriteFile(filePath, []byte(saved), 0600))

	bm, err := newBookMark(filePath, logging.NewSlogNop(), time.Second)
	require.NoError(t, err)
	defer bm.Stop()

	require.False(t, bm.isEmpty())
	require.Equal(t, saved, bm.bookmarkStr.Load())

	// Saving before a new event has been read keeps the loaded position.
	bm.save()
	content, err := os.ReadFile(filePath)
	require.NoError(t, err)
	require.Equal(t, saved, string(content))
}

func TestNewBookMarkInvalidContent(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "bookmark.xml")
	require.NoError(t, os.WriteFile(filePath, []byte("not a bookmark"), 0600))

	bm, err := newBookMark(filePath, logging.NewSlogNop(), time.Second)
	require.NoError(t, err)
	defer bm.Stop()

	require.True(t, bm.isEmpty())
	require.Equal(t, "", bm.bookmarkStr.Load())
}
