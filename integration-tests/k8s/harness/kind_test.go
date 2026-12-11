package harness

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSplitPinnedImage(t *testing.T) {
	const digest = "sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662"
	for _, tc := range []struct {
		image, tagged, pinned string
	}{
		{"busybox:1.36", "busybox:1.36", ""},
		{"busybox:1.36@" + digest, "docker.io/library/busybox:1.36", "docker.io/library/busybox@" + digest},
		{"prom/blackbox-exporter:v0.25.0@" + digest, "docker.io/prom/blackbox-exporter:v0.25.0", "docker.io/prom/blackbox-exporter@" + digest},
		{"mcr.microsoft.com/mssql/server:2022-latest@" + digest, "mcr.microsoft.com/mssql/server:2022-latest", "mcr.microsoft.com/mssql/server@" + digest},
		{"localhost:5000/app:v1@" + digest, "localhost:5000/app:v1", "localhost:5000/app@" + digest},
	} {
		tagged, pinned, err := splitPinnedImage(tc.image)
		require.NoError(t, err, tc.image)
		require.Equal(t, tc.tagged, tagged, tc.image)
		require.Equal(t, tc.pinned, pinned, tc.image)
	}

	for _, image := range []string{"busybox@" + digest, "localhost:5000/app@" + digest} {
		_, _, err := splitPinnedImage(image)
		require.Error(t, err, image)
	}
}
