package cadvisor

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/cadvisor/lib/container"
	"github.com/google/cadvisor/lib/metrics"
	info "github.com/google/cadvisor/lib/model"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/clock"
)

type fakeInfoProvider struct {
	containers  map[string]*info.ContainerInfo
	err         error
	versionInfo *info.VersionInfo
	machineInfo *info.MachineInfo
}

func (f *fakeInfoProvider) GetRequestedContainersInfo(string, info.RequestOptions) (map[string]*info.ContainerInfo, error) {
	return f.containers, f.err
}

func (f *fakeInfoProvider) GetVersionInfo() (*info.VersionInfo, error) {
	if f.versionInfo == nil {
		return &info.VersionInfo{}, nil
	}
	return f.versionInfo, nil
}

func (f *fakeInfoProvider) GetMachineInfo() (*info.MachineInfo, error) {
	if f.machineInfo == nil {
		return &info.MachineInfo{}, nil
	}
	return f.machineInfo, nil
}

func collectOOMMetric(t *testing.T, col prometheus.Collector, containerID string) float64 {
	t.Helper()
	reg := prometheus.NewRegistry()
	require.NoError(t, reg.Register(col))

	mfs, err := reg.Gather()
	require.NoError(t, err)

	for _, mf := range mfs {
		if mf.GetName() != "container_oom_events_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			if hasLabel(m, "id", containerID) {
				return m.GetCounter().GetValue()
			}
		}
	}
	t.Fatalf("metric container_oom_events_total not found for id=%q", containerID)
	return 0
}

func hasLabel(m *dto.Metric, name, val string) bool {
	for _, lp := range m.GetLabel() {
		if lp.GetName() == name && lp.GetValue() == val {
			return true
		}
	}
	return false
}

func newTestOOMCollector(p infoProvider) prometheus.Collector {
	return metrics.NewPrometheusCollector(
		p,
		metrics.DefaultContainerLabels,
		container.MetricSet{container.OOMMetrics: {}},
		clock.RealClock{},
		info.RequestOptions{IdType: info.TypeName, Count: 1, Recursive: true},
	)
}

func feedLines(parser *oomParser, tracker *oomTracker, lines ...string) {
	for _, line := range lines {
		if name, ok := parser.parseLine(line); ok {
			tracker.record(name)
		}
	}
}

func TestContainerOOMEventsTotal_TracksOOMKills(t *testing.T) {
	const name = "/system.slice/docker-abc123.scope"
	provider := &fakeInfoProvider{
		containers: map[string]*info.ContainerInfo{
			name: {
				ContainerReference: info.ContainerReference{Name: name},
				Stats: []*info.ContainerStats{
					{Timestamp: time.Unix(1700000000, 0)},
				},
			},
		},
	}

	tracker := newOOMTracker()
	col := newTestOOMCollector(wrapForOOM(provider, tracker))

	require.Equal(t, float64(0), collectOOMMetric(t, col, name))

	var parser oomParser
	event := []string{
		"stress invoked oom-killer: gfp_mask=0xcc0(GFP_KERNEL), order=0, oom_score_adj=0",
		"CPU: 0 PID: 12345 Comm: stress Not tainted 6.8.0-45-generic #45-Ubuntu",
		"oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=docker-abc123.scope,mems_allowed=0,oom_memcg=/system.slice/docker-abc123.scope,task_memcg=/system.slice/docker-abc123.scope,task=stress,pid=12345,uid=0",
		// Must not double-count after oom-kill already closed the event.
		"Out of memory: Killed process 12345 (stress) total-vm:524288kB, anon-rss:512000kB, file-rss:0kB, shmem-rss:0kB",
	}

	feedLines(&parser, tracker, event...)
	require.Equal(t, float64(1), collectOOMMetric(t, col, name))

	feedLines(&parser, tracker, event...)
	require.Equal(t, float64(2), collectOOMMetric(t, col, name))
}

func TestContainerOOMEventsTotal_LegacyAndSystemOOM(t *testing.T) {
	const (
		legacyContainer = "/mem2"
		rootContainer   = "/"
	)
	provider := &fakeInfoProvider{
		containers: map[string]*info.ContainerInfo{
			legacyContainer: {
				ContainerReference: info.ContainerReference{Name: legacyContainer},
				Stats:              []*info.ContainerStats{{Timestamp: time.Unix(1700000000, 0)}},
			},
			rootContainer: {
				ContainerReference: info.ContainerReference{Name: rootContainer},
				Stats:              []*info.ContainerStats{{Timestamp: time.Unix(1700000000, 0)}},
			},
		},
	}

	tracker := newOOMTracker()
	col := newTestOOMCollector(wrapForOOM(provider, tracker))

	var parser oomParser
	feedLines(&parser, tracker,
		"docker0: port 2 entered forwarding state",
		"memorymonster invoked oom-killer: gfp_mask=0xd0, order=0, oom_score_adj=0",
		"Task in /mem2 killed as a result of limit of /mem3",
		"Killed process 13536 (memorymonster) total-vm:33558652kB, anon-rss:920kB, file-rss:452kB",
		"badsysprogram invoked oom-killer: gfp_mask=0x280da, order=0, oom_score_adj=0",
		"Out of memory: Kill process 1532 (badsysprogram) score 919 or sacrifice child",
		"Killed process 1532 (badsysprogram) total-vm:1641388kB, anon-rss:1595164kB, file-rss:76kB",
	)

	require.Equal(t, float64(1), collectOOMMetric(t, col, legacyContainer))
	require.Equal(t, float64(1), collectOOMMetric(t, col, rootContainer))
}

func TestOOMParser_TruncatedAndNestedSequences(t *testing.T) {
	var parser oomParser

	// Unfinished sequence does not emit an event.
	name, ok := parser.parseLine("proc invoked oom-killer: gfp_mask=0x0")
	require.False(t, ok)
	require.Empty(t, name)

	// Legacy line followed by a fresh invoked oom-killer resets the pending container to "/".
	name, ok = parser.parseLine("Task in /stale killed as a result of limit of /stale")
	require.False(t, ok)
	require.Empty(t, name)

	name, ok = parser.parseLine("proc2 invoked oom-killer: gfp_mask=0x0")
	require.False(t, ok)
	require.Empty(t, name)

	name, ok = parser.parseLine("oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=c1,mems_allowed=0,oom_memcg=/kubepods/p1,task_memcg=kubepods/p1/c1,task=app,pid=42,uid=0")
	require.True(t, ok)
	require.Equal(t, "/kubepods/p1/c1", name)

	// Orphan Killed process line outside an OOM sequence is ignored.
	name, ok = parser.parseLine("Killed process 99 (other) total-vm:100kB")
	require.False(t, ok)
	require.Empty(t, name)
}

func TestOOMInfoProvider_DoesNotMutateCachedStats(t *testing.T) {
	const name = "/system.slice/docker-cache.scope"
	cachedStats := &info.ContainerStats{Timestamp: time.Unix(1700000000, 0)}
	cachedInfo := &info.ContainerInfo{
		ContainerReference: info.ContainerReference{Name: name},
		Stats:              []*info.ContainerStats{cachedStats},
	}
	provider := &fakeInfoProvider{
		containers: map[string]*info.ContainerInfo{name: cachedInfo},
	}

	require.Same(t, provider, wrapForOOM(provider, nil))

	tracker := newOOMTracker()
	tracker.record(name)
	wrapped := wrapForOOM(provider, tracker)

	infos, err := wrapped.GetRequestedContainersInfo("/", info.RequestOptions{})
	require.NoError(t, err)
	require.Equal(t, uint64(1), infos[name].Stats[0].OOMEvents)
	require.Equal(t, uint64(0), cachedStats.OOMEvents)
	require.Equal(t, uint64(0), cachedInfo.Stats[0].OOMEvents)
}

func TestOOMInfoProvider_NilEntriesAndPartialError(t *testing.T) {
	const (
		validName = "/valid"
		zeroName  = "/zero"
	)
	partialErr := errors.New("partial failure")
	provider := &fakeInfoProvider{
		containers: map[string]*info.ContainerInfo{
			validName: {
				ContainerReference: info.ContainerReference{Name: validName},
				Stats:              []*info.ContainerStats{nil, {Timestamp: time.Unix(1700000000, 0)}},
			},
			zeroName: {
				ContainerReference: info.ContainerReference{Name: zeroName},
				Stats:              []*info.ContainerStats{{Timestamp: time.Unix(1700000000, 0)}},
			},
			"/nil-info": nil,
		},
		err: partialErr,
	}

	tracker := newOOMTracker()
	tracker.record(validName)
	wrapped := wrapForOOM(provider, tracker)

	infos, err := wrapped.GetRequestedContainersInfo("/", info.RequestOptions{})
	require.ErrorIs(t, err, partialErr)
	require.Nil(t, infos["/nil-info"])
	require.Nil(t, infos[validName].Stats[0])
	require.Equal(t, uint64(1), infos[validName].Stats[1].OOMEvents)
	require.Equal(t, uint64(0), infos[zeroName].Stats[0].OOMEvents)
}

func TestOOMInfoProvider_DelegatesVersionAndMachineInfo(t *testing.T) {
	ver := &info.VersionInfo{KernelVersion: "6.8.0"}
	mach := &info.MachineInfo{NumCores: 8}
	provider := &fakeInfoProvider{versionInfo: ver, machineInfo: mach}

	wrapped := wrapForOOM(provider, newOOMTracker())
	gotVer, err := wrapped.GetVersionInfo()
	require.NoError(t, err)
	require.Same(t, ver, gotVer)

	gotMach, err := wrapped.GetMachineInfo()
	require.NoError(t, err)
	require.Same(t, mach, gotMach)
}

func TestOOMTracker_InstanceIsolation(t *testing.T) {
	const name = "/system.slice/docker-iso.scope"
	first := newOOMTracker()
	second := newOOMTracker()

	first.record(name)
	first.record("")

	require.Equal(t, uint64(1), first.count(name))
	require.Equal(t, uint64(0), first.count(""))
	require.Equal(t, uint64(0), second.count(name))
}

func TestOOMInfoProvider_ConcurrentAccess(t *testing.T) {
	const nameA = "/system.slice/docker-a.scope"
	const nameB = "/system.slice/docker-b.scope"
	provider := &fakeInfoProvider{
		containers: map[string]*info.ContainerInfo{
			nameA: {
				ContainerReference: info.ContainerReference{Name: nameA},
				Stats:              []*info.ContainerStats{{Timestamp: time.Unix(1700000000, 0)}},
			},
			nameB: {
				ContainerReference: info.ContainerReference{Name: nameB},
				Stats:              []*info.ContainerStats{{Timestamp: time.Unix(1700000000, 0)}},
			},
		},
	}

	tracker := newOOMTracker()
	col := newTestOOMCollector(wrapForOOM(provider, tracker))

	const (
		writers         = 4
		eventsPerWriter = 50
		readers         = 4
	)
	errCh := make(chan error, readers*25*2)
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range eventsPerWriter {
				tracker.record(nameA)
				tracker.record(nameB)
			}
		}()
	}
	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				reg := prometheus.NewRegistry()
				if err := reg.Register(col); err != nil {
					errCh <- err
					return
				}
				if _, err := reg.Gather(); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}

	expected := float64(writers * eventsPerWriter)
	require.Equal(t, expected, collectOOMMetric(t, col, nameA))
	require.Equal(t, expected, collectOOMMetric(t, col, nameB))
}

func TestExtractKmsgMessage(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{
			name: "standard record",
			raw:  "6,1804,47700428483,-;wlp4s0: associated\n",
			want: "wlp4s0: associated",
			ok:   true,
		},
		{
			name: "strips continuation dictionary lines",
			raw:  "4,1040,123456850,-;oom-kill:constraint=CONSTRAINT_MEMCG\n SUBSYSTEM=cgroup\n",
			want: "oom-kill:constraint=CONSTRAINT_MEMCG",
			ok:   true,
		},
		{
			name: "preserves semicolons in body",
			raw:  "6,1,2,-;first;second\n",
			want: "first;second",
			ok:   true,
		},
		{
			name: "missing semicolon",
			raw:  "malformed line without separator\n",
			ok:   false,
		},
		{
			name: "empty body",
			raw:  "6,1,2,-;\n",
			ok:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := extractKmsgMessage([]byte(tc.raw))
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestOOMInfoProvider_MetricDisabledPassThrough(t *testing.T) {
	provider := &fakeInfoProvider{
		containers: map[string]*info.ContainerInfo{
			"/c": {
				ContainerReference: info.ContainerReference{Name: "/c"},
				Stats:              []*info.ContainerStats{{Timestamp: time.Unix(1700000000, 0)}},
			},
		},
	}
	col := newTestOOMCollector(wrapForOOM(provider, nil))
	require.Equal(t, float64(0), collectOOMMetric(t, col, "/c"))
}
