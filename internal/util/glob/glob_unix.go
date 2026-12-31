//go:build !windows

package glob

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/bmatcuk/doublestar/v4"
)

// defaultGlobber implements Globber with default options (case-sensitive).
type defaultGlobber struct{}

// NewGlobber creates a new Globber appropriate for the current platform.
func NewGlobber() Globber {
	return &defaultGlobber{}
}

func (g *defaultGlobber) FilepathGlob(pattern string) ([]string, error) {
	if pattern == "" {
		return nil, nil
	}

	// Match FilepathGlob's path normalization and handling of root, "." and "..".
	pattern = filepath.Clean(pattern)
	base, relative := doublestar.SplitPattern(pattern)
	if relative == "" || relative == "." || relative == ".." {
		matches, err := doublestar.FilepathGlob(pattern, doublestar.WithFailOnIOErrors())
		if errors.Is(err, fs.ErrPermission) || errors.Is(err, doublestar.ErrBadPattern) {
			return matches, err
		}
		return matches, nil
	}

	fsys := &permissionFS{FS: os.DirFS(base), base: base}
	matches, err := doublestar.Glob(fsys, relative)
	if err != nil {
		return nil, err
	}
	for i := range matches {
		matches[i] = filepath.Join(base, matches[i])
	}
	return matches, fsys.permissionErr
}

func (g *defaultGlobber) PathMatch(pattern, path string) (bool, error) {
	return doublestar.PathMatch(pattern, path)
}

// permissionFS records a permission failure while letting doublestar continue
// traversing readable paths with its default error handling.
type permissionFS struct {
	fs.FS
	base          string
	permissionErr error
}

func (f *permissionFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.FS, name)
	f.recordPermissionError("readdir", name, err)
	return entries, err
}

func (f *permissionFS) Stat(name string) (fs.FileInfo, error) {
	info, err := fs.Stat(f.FS, name)
	f.recordPermissionError("stat", name, err)
	return info, err
}

func (f *permissionFS) recordPermissionError(op, name string, err error) {
	if f.permissionErr != nil || !errors.Is(err, fs.ErrPermission) {
		return
	}
	// os.DirFS reports paths relative to its base. Include the base in the diagnostic.
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		op, err = pathErr.Op, pathErr.Err
	}
	f.permissionErr = &fs.PathError{Op: op, Path: filepath.Join(f.base, name), Err: err}
}
