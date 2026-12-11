//go:build !windows

package file

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// createUnreadable creates path for appending without read permission.
func createUnreadable(t *testing.T, path string) *os.File {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o000)
	require.NoError(t, err)
	return f
}

// makeReadable lets others read the file f was created at by createUnreadable.
func makeReadable(t *testing.T, f *os.File, path string) *os.File {
	require.NoError(t, os.Chmod(path, 0o644))
	return f
}
