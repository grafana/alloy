//go:build linux && (arm64 || amd64)

package ebpf

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/ebpf-profiler/tracer"
)

func TestPIDNamespaceTranslationMode(t *testing.T) {
	for _, tt := range []struct {
		name     string
		inode    uint64
		expected tracer.PIDNamespaceTranslationMode
	}{
		{name: "initial namespace", inode: 4026531836, expected: tracer.PIDNamespaceTranslationModeNone},
		{name: "nested namespace", inode: 4026532264, expected: tracer.PIDNamespaceTranslationModeAuto},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, pidNamespaceTranslationMode(tt.inode))
		})
	}
}

func TestPIDNamespaceInode(t *testing.T) {
	inode, err := pidNamespaceInode(selfPIDNamespacePath)
	require.NoError(t, err)
	require.NotZero(t, inode)

	_, err = pidNamespaceInode(filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)
}
