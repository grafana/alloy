package glob

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPathMatchCaseInsensitive(t *testing.T) {
	dir := t.TempDir()

	tests := []struct {
		name    string
		pattern string
		path    string
		want    bool
	}{
		{
			name:    "uppercase pattern",
			pattern: filepath.Join(dir, "*.LOG"),
			path:    filepath.Join(dir, "test.log"),
			want:    true,
		},
		{
			name:    "uppercase path",
			pattern: filepath.Join(dir, "*.log"),
			path:    filepath.Join(dir, "TEST.LOG"),
			want:    true,
		},
		{
			name:    "mixed case directory",
			pattern: filepath.Join(dir, "Logs", "*.log"),
			path:    filepath.Join(dir, "logs", "test.log"),
			want:    true,
		},
		{
			name:    "different extension",
			pattern: filepath.Join(dir, "*.gz"),
			path:    filepath.Join(dir, "test.log"),
			want:    false,
		},
		{
			name:    "different directory",
			pattern: filepath.Join(dir, "other", "*.LOG"),
			path:    filepath.Join(dir, "test.log"),
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := pathMatchCaseInsensitive(tt.pattern, tt.path)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
