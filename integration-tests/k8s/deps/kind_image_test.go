package deps

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManifestImages(t *testing.T) {
	manifest := `
containers:
  - name: a
    image: busybox:1.36@sha256:abc
  - image: "eclipse-temurin:21"
initContainers:
  - name: b
    image: busybox:1.36@sha256:abc # same image again
`
	require.Equal(t, []string{"busybox:1.36@sha256:abc", "eclipse-temurin:21"}, manifestImages(manifest))
}

// TestManifestImagesPinned checks every third-party image in the embedded
// manifests is pinned to a digest. Images built from this repo are not.
func TestManifestImagesPinned(t *testing.T) {
	local := []string{"__ALLOY_IMAGE__", "otel-gen:latest", "prom-gen:latest"}
	files, err := filepath.Glob("manifests/*.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		content, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, image := range manifestImages(string(content)) {
			if !slices.Contains(local, image) {
				require.True(t, strings.Contains(image, "@sha256:"), "%s: image %s is not pinned to a digest", file, image)
			}
		}
	}
}
