//go:build linux

package process

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/service/livedebugging"
)

func TestJoinOnlyUpdates(t *testing.T) {
	proc := t.TempDir()
	t.Setenv("HOST_PROC", proc)
	id := strings.Repeat("a", 64)
	for pid, container := range map[string]string{"10": id, "20": ""} {
		dir := filepath.Join(proc, pid)
		require.NoError(t, os.Mkdir(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "cgroup"), []byte("0::/"+container+"\n"), 0600))
	}
	args := DefaultConfig
	args.JoinOnly = true
	args.RefreshInterval = time.Hour
	args.DiscoverConfig = DiscoverConfig{ContainerID: true}
	states := make(chan []discovery.Target, 1)
	c, err := New(component.Options{
		Logger: slog.Default(),
		OnStateChange: func(e component.Exports) {
			states <- e.(discovery.Exports).Targets
		},
		GetServiceData: func(string) (any, error) { return livedebugging.NewLiveDebugging(), nil },
	}, args)
	require.NoError(t, err)
	c.procRoot = proc
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	next := func() []discovery.Target {
		t.Helper()
		select {
		case targets := <-states:
			return targets
		case <-time.After(5 * time.Second):
			t.Fatal("no discovery update")
			return nil
		}
	}
	require.Empty(t, next())
	args.Join = []discovery.Target{discovery.NewTargetFromMap(map[string]string{"__container_id__": id})}
	require.NoError(t, c.Update(args))
	targets := next()
	require.Len(t, targets, 1)
	pid, _ := targets[0].Get(labelProcessID)
	require.Equal(t, "10", pid)

	args.Join = nil
	require.NoError(t, c.Update(args))
	require.Empty(t, next())

	args.JoinOnly = false
	require.NoError(t, c.Update(args))
	require.ElementsMatch(t, convertProcesses([]process{{pid: "10", containerID: id}, {pid: "20"}}), next())
}
