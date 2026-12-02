//go:build linux

package process

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/discovery"
)

func TestDiscoverJoinOnly(t *testing.T) {
	proc := t.TempDir()
	t.Setenv("HOST_PROC", proc)
	included, excluded := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, p := range []struct {
		pid, cgroup string
		validExe    bool
	}{
		{"10", included, true},
		{"11", included, true},
		{"12", included, false},
		{"20", excluded, false},
		{"30", "", false},
	} {
		dir := filepath.Join(proc, p.pid)
		require.NoError(t, os.Mkdir(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "cgroup"), []byte("0::/"+p.cgroup+"\n"), 0600))
		exe := filepath.Join(dir, "exe")
		if p.validExe {
			require.NoError(t, os.Symlink("/usr/bin/java", exe))
		} else {
			// A regular file makes readlink fail even when the tests run as root.
			require.NoError(t, os.WriteFile(exe, nil, 0600))
		}
	}

	external := discovery.NewTargetFromMap(map[string]string{
		"__meta_kubernetes_pod_container_id": "containerd://" + included,
		"pod":                                "selected",
	})
	joins := indexJoinTargets([]discovery.Target{external})
	cfg := DiscoverConfig{Exe: true, ContainerID: true}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	ps, err := discover(logger, proc, &cfg, joins.byID)
	require.NoError(t, err)
	require.Len(t, ps, 2)
	expected := []discovery.Target{}
	for _, pid := range []string{"10", "11"} {
		b := discovery.NewTargetBuilderFrom(external)
		b.Set(labelProcessID, pid)
		b.Set(labelProcessContainerID, included)
		b.Set(labelProcessExe, "/usr/bin/java")
		expected = append(expected, b.Target())
	}
	require.ElementsMatch(t, expected, joins.join(convertProcesses(ps), true))
	require.Contains(t, logs.String(), "pid=12")
	require.NotContains(t, logs.String(), "pid=20")
	require.NotContains(t, logs.String(), "pid=30")

	logs.Reset()
	_, err = discover(logger, proc, &cfg, nil)
	require.NoError(t, err)
	require.Contains(t, logs.String(), "pid=20")
	require.Contains(t, logs.String(), "pid=30")
}
