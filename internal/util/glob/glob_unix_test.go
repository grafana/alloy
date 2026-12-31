//go:build !windows

package glob

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bmatcuk/doublestar/v4"
)

func TestFilepathGlobPermissions(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "a-blocked")
	readable := filepath.Join(dir, "b-readable")
	for _, path := range []string{blocked, readable} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "app.log"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(blocked, 0o700); err != nil {
			t.Error(err)
		}
	})
	if _, err := os.ReadDir(blocked); err == nil {
		t.Skip("test requires directory permissions to be enforced")
	} else if !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}

	appLog := filepath.Join(readable, "app.log")
	tests := []struct {
		name    string
		pattern string
		matches []string
		err     error
		errPath string
	}{
		{"recursive", filepath.Join(dir, "**", "*.log"), []string{appLog}, fs.ErrPermission, blocked},
		{"wildcard directory", filepath.Join(dir, "*", "*.log"), []string{appLog}, fs.ErrPermission, blocked},
		{"brace alternatives", filepath.Join(dir, "{a-blocked,b-readable}", "*.log"), []string{appLog}, fs.ErrPermission, blocked},
		{"literal directory", filepath.Join(blocked, "*.log"), nil, fs.ErrPermission, blocked},
		{"literal file", filepath.Join(blocked, "app.log"), nil, fs.ErrPermission, filepath.Join(blocked, "app.log")},
		{"missing directory", filepath.Join(dir, "missing", "*.log"), nil, nil, ""},
		{"no matches", filepath.Join(readable, "*.txt"), nil, nil, ""},
		{"empty pattern", "", nil, nil, ""},
		{"malformed pattern", filepath.Join(blocked, "["), nil, doublestar.ErrBadPattern, ""},
	}

	globber := NewGlobber()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matches, err := globber.FilepathGlob(tt.pattern)
			if !errors.Is(err, tt.err) {
				t.Errorf("error = %v, want %v", err, tt.err)
			}
			if !slices.Equal(matches, tt.matches) {
				t.Errorf("matches = %v, want %v", matches, tt.matches)
			}
			if tt.errPath != "" {
				var pathErr *fs.PathError
				if !errors.As(err, &pathErr) || pathErr.Path != tt.errPath {
					t.Errorf("error = %v, want a path error for %q", err, tt.errPath)
				}
			}
		})
	}
}
