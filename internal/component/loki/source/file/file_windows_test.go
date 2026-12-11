//go:build windows

package file

import (
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// createUnreadable creates path for appending and holds it without sharing, so
// other opens fail with a sharing violation.
func createUnreadable(t *testing.T, path string) *os.File {
	p, err := syscall.UTF16PtrFromString(path)
	require.NoError(t, err)
	h, err := syscall.CreateFile(p, syscall.FILE_APPEND_DATA, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	return os.NewFile(uintptr(h), path)
}

// makeReadable lets others read the file f was created at by createUnreadable.
func makeReadable(t *testing.T, f *os.File, path string) *os.File {
	require.NoError(t, f.Close())
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	require.NoError(t, err)
	return f
}
