//go:build linux && (arm64 || amd64)

package ebpf

import (
	"fmt"
	"syscall"

	"go.opentelemetry.io/ebpf-profiler/tracer"
)

const (
	selfPIDNamespacePath = "/proc/self/ns/pid"

	// initialPIDNamespaceInode is the inode number the kernel reserves for the initial PID
	// namespace (PROC_PID_INIT_INO in include/linux/proc_ns.h).
	initialPIDNamespaceInode uint64 = 0xEFFFFFFC
)

// pidNamespaceInode returns the inode number that identifies the PID namespace at path.
func pidNamespaceInode(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, fmt.Errorf("stat %s: %w", path, err)
	}
	return st.Ino, nil
}

// pidNamespaceTranslationMode picks how the profiler maps kernel PIDs to the PIDs Alloy reads
// from /proc. The two only differ when Alloy runs outside the initial PID namespace, for example
// on WSL2 or in Docker-in-Docker. Translation stays off in the initial namespace because it
// disables the profiler's process exit notifications.
func pidNamespaceTranslationMode(inode uint64) tracer.PIDNamespaceTranslationMode {
	if inode == initialPIDNamespaceInode {
		return tracer.PIDNamespaceTranslationModeNone
	}
	return tracer.PIDNamespaceTranslationModeAuto
}
