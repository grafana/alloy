package common

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/grafana/ckit/peer"
	"github.com/grafana/ckit/shard"
	"github.com/prometheus/common/model"
	"golang.org/x/exp/maps"

	"github.com/grafana/alloy/internal/component"
	alloyprom "github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/component/prometheus/operator"
	"github.com/grafana/alloy/internal/service/cluster"
	"github.com/grafana/alloy/internal/service/http"
	"github.com/grafana/alloy/internal/service/labelstore"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/config"
	"github.com/prometheus/prometheus/discovery"
	"github.com/prometheus/prometheus/discovery/targetgroup"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/scrape"
	"k8s.io/apimachinery/pkg/util/intstr"

	promopv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	promopv1alpha1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	toolscache "k8s.io/client-go/tools/cache"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestCrdManager(t *testing.T, logger *slog.Logger, args *operator.Arguments, reg prometheus.Registerer) *crdManager {
	t.Helper()

	m := newCrdManager(
		component.Options{
			Logger:         logger,
			Registerer:     reg,
			GetServiceData: func(name string) (any, error) { return nil, nil },
		},
		cluster.Mock(),
		logger,
		args,
		KindServiceMonitor,
		labelstore.New(logger, prometheus.NewRegistry()),
	)
	m.discoveryManager = newMockDiscoveryManager()
	m.scrapeManager = newMockScrapeManager()
	return m
}

func TestClearConfigsSameNsSamePrefix(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	m := newCrdManager(
		component.Options{
			Logger:         logger,
			GetServiceData: func(name string) (any, error) { return nil, nil },
		},
		cluster.Mock(),
		logger,
		&operator.DefaultArguments,
		KindServiceMonitor,
		labelstore.New(logger, prometheus.DefaultRegisterer),
	)

	m.discoveryManager = newMockDiscoveryManager()
	m.scrapeManager = newMockScrapeManager()

	targetPort := intstr.FromInt(9090)
	m.onAddServiceMonitor(&promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "monitoring",
			Name:      "svcmonitor",
		},
		Spec: promopv1.ServiceMonitorSpec{
			Selector: metav1.LabelSelector{
				MatchLabels: map[string]string{
					"group": "my-group",
				},
			},
			Endpoints: []promopv1.Endpoint{
				{
					TargetPort:    &targetPort,
					ScrapeTimeout: "5s",
					Interval:      "10s",
				},
			},
		},
	})
	m.onAddServiceMonitor(&promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "monitoring",
			Name:      "svcmonitor-another",
		},
		Spec: promopv1.ServiceMonitorSpec{
			Selector: metav1.LabelSelector{
				MatchLabels: map[string]string{
					"group": "my-group",
				},
			},
			Endpoints: []promopv1.Endpoint{
				{
					TargetPort:    &targetPort,
					ScrapeTimeout: "5s",
					Interval:      "10s",
				},
			},
		}})

	require.ElementsMatch(t, []string{"serviceMonitor/monitoring/svcmonitor-another/0", "serviceMonitor/monitoring/svcmonitor/0"}, maps.Keys(m.discoveryConfigs))
	m.clearConfigs("monitoring", "svcmonitor")
	require.ElementsMatch(t, []string{"monitoring/svcmonitor", "monitoring/svcmonitor-another"}, maps.Keys(m.crdsToMapKeys))
	require.ElementsMatch(t, []string{"serviceMonitor/monitoring/svcmonitor-another/0"}, maps.Keys(m.discoveryConfigs))
	require.ElementsMatch(t, []string{"serviceMonitor/monitoring/svcmonitor-another"}, maps.Keys(m.debugInfo))
}

func TestAddServiceMonitorArbitraryFileAccessWarning(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	reg := prometheus.NewRegistry()
	args := operator.DefaultArguments
	m := newTestCrdManager(t, logger, &args, reg)
	m.serviceMonitorSettings.AllowArbitraryFileAccess = true

	m.onAddServiceMonitor(&promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "monitoring",
			Name:      "svcmonitor",
		},
		Spec: promopv1.ServiceMonitorSpec{
			Endpoints: []promopv1.Endpoint{
				{BearerTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token"}, //nolint:staticcheck
				{
					HTTPConfigWithProxyAndTLSFiles: promopv1.HTTPConfigWithProxyAndTLSFiles{
						HTTPConfigWithTLSFiles: promopv1.HTTPConfigWithTLSFiles{
							TLSConfig: &promopv1.TLSConfig{
								TLSFilesConfig: promopv1.TLSFilesConfig{CAFile: "/etc/prometheus/ca.crt"},
							},
						},
					},
				},
			},
		},
	})

	require.Contains(t, logs.String(), "serviceMonitor endpoint references an arbitrary file")
	require.Contains(t, logs.String(), "endpoint=0")
	require.Contains(t, logs.String(), "field=bearerTokenFile")
	require.Contains(t, logs.String(), "endpoint=1")
	require.Contains(t, logs.String(), "field=tlsConfig.caFile")
}

func TestAddServiceMonitorArbitraryFileAccessWarningLogsAllEndpointsWhenDisallowed(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	reg := prometheus.NewRegistry()
	args := operator.DefaultArguments
	m := newTestCrdManager(t, logger, &args, reg)
	m.serviceMonitorSettings.AllowArbitraryFileAccess = false

	m.onAddServiceMonitor(&promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "monitoring",
			Name:      "svcmonitor",
		},
		Spec: promopv1.ServiceMonitorSpec{
			Endpoints: []promopv1.Endpoint{
				{BearerTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token"}, //nolint:staticcheck
				{
					HTTPConfigWithProxyAndTLSFiles: promopv1.HTTPConfigWithProxyAndTLSFiles{
						HTTPConfigWithTLSFiles: promopv1.HTTPConfigWithTLSFiles{
							TLSConfig: &promopv1.TLSConfig{
								TLSFilesConfig: promopv1.TLSFilesConfig{CAFile: "/etc/prometheus/ca.crt"},
							},
						},
					},
				},
			},
		},
	})

	// Generation rejects and breaks at endpoint 0, but both endpoints should still have been observed.
	require.Contains(t, logs.String(), "endpoint=0")
	require.Contains(t, logs.String(), "field=bearerTokenFile")
	require.Contains(t, logs.String(), "endpoint=1")
	require.Contains(t, logs.String(), "field=tlsConfig.caFile")

	debugInfo := m.debugInfo["serviceMonitor/monitoring/svcmonitor"]
	require.NotNil(t, debugInfo)
	require.Contains(t, debugInfo.ReconcileError, "disallowed because allow_arbitrary_file_access is false")
	require.Empty(t, m.scrapeConfigs)
}

func TestAddServiceMonitorArbitraryFileAccessWarningDeduplicatesResourceVersion(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	args := operator.DefaultArguments
	m := newTestCrdManager(t, logger, &args, prometheus.NewRegistry())
	m.serviceMonitorSettings.AllowArbitraryFileAccess = true

	sm := &promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:       "monitoring",
			Name:            "svcmonitor",
			ResourceVersion: "1",
		},
		Spec: promopv1.ServiceMonitorSpec{
			Endpoints: []promopv1.Endpoint{
				{BearerTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token"}, //nolint:staticcheck
			},
		},
	}

	m.onAddServiceMonitor(sm)
	m.onAddServiceMonitor(sm)

	require.Equal(t, 1, strings.Count(logs.String(), "field=bearerTokenFile"))

	updated := sm.DeepCopy()
	updated.ResourceVersion = "2"
	m.onUpdateServiceMonitor(sm, updated)

	require.Equal(t, 2, strings.Count(logs.String(), "field=bearerTokenFile"))
}

func TestAddServiceMonitorAllowArbitraryFileAccessThreadsThrough(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	args := operator.DefaultArguments
	m := newTestCrdManager(t, logger, &args, prometheus.NewRegistry())

	m.onAddServiceMonitor(&promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "monitoring",
			Name:      "svcmonitor",
		},
		Spec: promopv1.ServiceMonitorSpec{
			Endpoints: []promopv1.Endpoint{
				{BearerTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token"}, //nolint:staticcheck
			},
		},
	})

	require.Empty(t, m.scrapeConfigs)
	debugInfo := m.debugInfo["serviceMonitor/monitoring/svcmonitor"]
	require.NotNil(t, debugInfo)
	require.Contains(t, debugInfo.ReconcileError, "disallowed because allow_arbitrary_file_access is false")
}

func TestAddServiceMonitorDoesNotStorePartialConfigsOnError(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	args := operator.DefaultArguments
	m := newTestCrdManager(t, logger, &args, prometheus.NewRegistry())

	targetPort := intstr.FromInt(9090)
	m.onAddServiceMonitor(&promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "monitoring",
			Name:      "svcmonitor",
		},
		Spec: promopv1.ServiceMonitorSpec{
			Endpoints: []promopv1.Endpoint{
				{TargetPort: &targetPort},
				{BearerTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token"}, //nolint:staticcheck
			},
		},
	})

	require.Empty(t, m.discoveryConfigs)
	require.Empty(t, m.scrapeConfigs)
	require.Empty(t, m.crdsToMapKeys)
	debugInfo := m.debugInfo["serviceMonitor/monitoring/svcmonitor"]
	require.NotNil(t, debugInfo)
	require.Contains(t, debugInfo.ReconcileError, "disallowed because allow_arbitrary_file_access is false")
}

func TestClearConfigsProbe(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	m := newCrdManager(
		component.Options{
			Logger:         logger,
			GetServiceData: func(name string) (any, error) { return nil, nil },
		},
		cluster.Mock(),
		logger,
		&operator.DefaultArguments,
		KindProbe,
		labelstore.New(logger, prometheus.DefaultRegisterer),
	)

	m.discoveryManager = newMockDiscoveryManager()
	m.scrapeManager = newMockScrapeManager()

	m.onAddProbe(&promopv1.Probe{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "monitoring",
			Name:      "probe",
		},
		Spec: promopv1.ProbeSpec{},
	})
	m.onAddProbe(&promopv1.Probe{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "monitoring",
			Name:      "probe-another",
		},
		Spec: promopv1.ProbeSpec{}})

	require.ElementsMatch(t, []string{"probe/monitoring/probe-another", "probe/monitoring/probe"}, maps.Keys(m.discoveryConfigs))
	m.clearConfigs("monitoring", "probe")
	require.ElementsMatch(t, []string{"monitoring/probe", "monitoring/probe-another"}, maps.Keys(m.crdsToMapKeys))
	require.ElementsMatch(t, []string{"probe/monitoring/probe-another"}, maps.Keys(m.discoveryConfigs))
	require.ElementsMatch(t, []string{"probe/monitoring/probe-another"}, maps.Keys(m.debugInfo))
}

func TestAddDebugInfoScrapeConfigsURL(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	m := newCrdManager(
		component.Options{
			ID:     "prometheus.operator.probes.blackbox_exporter_probe",
			Logger: logger,
			GetServiceData: func(name string) (any, error) {
				return http.Data{
					HTTPListenAddr: "localhost:12345",
					BaseHTTPPath:   "/api/v0/component/",
				}, nil
			},
		},
		cluster.Mock(),
		logger,
		&operator.DefaultArguments,
		KindProbe,
		labelstore.New(logger, prometheus.DefaultRegisterer),
	)

	m.addDebugInfo("monitoring", "google", nil)

	debug := m.debugInfo["probe/monitoring/google"]
	require.NotNil(t, debug)
	require.Equal(t,
		"localhost:12345/api/v0/component/prometheus.operator.probes.blackbox_exporter_probe/scrapeConfig/monitoring/google",
		debug.ScrapeConfigsURL)
	require.NotContains(t, debug.ScrapeConfigsURL, "//")
}

type mockDiscoveryManager struct {
}

func newMockDiscoveryManager() *mockDiscoveryManager {
	return &mockDiscoveryManager{}
}

func (m *mockDiscoveryManager) Run() error {
	return nil
}

func (m *mockDiscoveryManager) SyncCh() <-chan map[string][]*targetgroup.Group {
	return nil
}

func (m *mockDiscoveryManager) ApplyConfig(cfg map[string]discovery.Configs) error {
	return nil
}

type mockScrapeManager struct {
}

func newMockScrapeManager() *mockScrapeManager {
	return &mockScrapeManager{}
}

func (m *mockScrapeManager) Run(tsets <-chan map[string][]*targetgroup.Group) error {
	return nil
}

func (m *mockScrapeManager) Stop() {

}

func (m *mockScrapeManager) TargetsActive() map[string][]*scrape.Target {
	return nil
}

func (m *mockScrapeManager) ApplyConfig(cfg *config.Config) error {
	return nil
}

// When an informer misses a watch delete, it passes a
// cache.DeletedFinalStateUnknown tombstone to DeleteFunc instead of the object.
func TestDeleteHandlersAcceptTombstones(t *testing.T) {
	meta := metav1.ObjectMeta{Namespace: "monitoring", Name: "gone"}
	tests := []struct {
		kind string
		add  func(m *crdManager)
		del  func(m *crdManager, obj any)
		obj  any
	}{
		{
			kind: KindServiceMonitor,
			add: func(m *crdManager) {
				m.onAddServiceMonitor(&promopv1.ServiceMonitor{ObjectMeta: meta, Spec: promopv1.ServiceMonitorSpec{Endpoints: []promopv1.Endpoint{{}}}})
			},
			del: (*crdManager).onDeleteServiceMonitor,
			obj: &promopv1.ServiceMonitor{ObjectMeta: meta},
		},
		{
			kind: KindPodMonitor,
			add: func(m *crdManager) {
				m.onAddPodMonitor(&promopv1.PodMonitor{ObjectMeta: meta, Spec: promopv1.PodMonitorSpec{PodMetricsEndpoints: []promopv1.PodMetricsEndpoint{{}}}})
			},
			del: (*crdManager).onDeletePodMonitor,
			obj: &promopv1.PodMonitor{ObjectMeta: meta},
		},
		{
			kind: KindProbe,
			add: func(m *crdManager) {
				m.onAddProbe(&promopv1.Probe{ObjectMeta: meta})
			},
			del: (*crdManager).onDeleteProbe,
			obj: &promopv1.Probe{ObjectMeta: meta},
		},
		{
			kind: KindScrapeConfig,
			add: func(m *crdManager) {
				m.onAddScrapeConfig(&promopv1alpha1.ScrapeConfig{ObjectMeta: meta, Spec: promopv1alpha1.ScrapeConfigSpec{
					StaticConfigs: []promopv1alpha1.StaticConfig{{Targets: []promopv1alpha1.Target{"1.2.3.4:9090"}}},
				}})
			},
			del: (*crdManager).onDeleteScrapeConfig,
			obj: &promopv1alpha1.ScrapeConfig{ObjectMeta: meta},
		},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)
			m := newCrdManager(
				component.Options{Logger: logger, GetServiceData: func(string) (any, error) { return nil, nil }},
				cluster.Mock(), logger, &operator.DefaultArguments, tt.kind,
				labelstore.New(logger, prometheus.NewRegistry()),
			)
			m.discoveryManager = newMockDiscoveryManager()
			m.scrapeManager = newMockScrapeManager()

			tt.add(m)
			require.NotEmpty(t, m.discoveryConfigs)

			require.NotPanics(t, func() {
				tt.del(m, toolscache.DeletedFinalStateUnknown{Key: "monitoring/gone", Obj: tt.obj})
			})
			require.Empty(t, m.discoveryConfigs)
		})
	}
}

// fakeCluster decides ownership of each key with owns. The other fields
// simulate a cluster that isn't ready, a lookup error and an empty cluster.
type fakeCluster struct {
	cluster.Cluster
	owns      func(shard.Key) bool
	notReady  bool
	lookupErr error
	noPeers   bool
}

func (c fakeCluster) Ready() bool { return !c.notReady }

func (c fakeCluster) Lookup(key shard.Key, _ int, _ shard.Op) ([]peer.Peer, error) {
	switch {
	case c.lookupErr != nil:
		return nil, c.lookupErr
	case c.noPeers:
		return nil, nil
	}
	return []peer.Peer{{Name: "owner", Self: c.owns(key)}}, nil
}

// peerOfCluster is instance self of a cluster of peers instances, splitting
// keys by modulo.
func peerOfCluster(self, peers uint64) fakeCluster {
	return fakeCluster{Cluster: cluster.Mock(), owns: func(k shard.Key) bool { return uint64(k)%peers == self }}
}

// ownerOf is the instance that peerOfCluster assigns a target to.
func ownerOf(t model.LabelSet, peers uint64) uint64 {
	return uint64(shard.StringKey(nonMetaLabelString(t))) % peers
}

// randomTargetSets builds a discovery result like the Prometheus discovery
// manager sends: jobs with identical SD configs get the same group pointers,
// and a job can also have groups of its own, empty groups or no groups.
func randomTargetSets(seed uint64) map[string][]*targetgroup.Group {
	r := rand.New(rand.NewPCG(seed, seed))
	newGroup := func(name string) *targetgroup.Group {
		g := &targetgroup.Group{Source: name, Labels: model.LabelSet{"__meta_kubernetes_namespace": "ns"}}
		if r.IntN(2) == 0 {
			g.Labels["__meta_kubernetes_pod_label_app"] = model.LabelValue(name)
		}
		if r.IntN(4) == 0 {
			g.Labels["team"] = "a" // A non-meta group label must not change ownership.
		}
		for i := range r.IntN(5) {
			t := model.LabelSet{model.AddressLabel: model.LabelValue(fmt.Sprintf("%s:%d", name, 8000+i))}
			if r.IntN(2) == 0 {
				t["__meta_kubernetes_pod_container_port_name"] = model.LabelValue(fmt.Sprintf("port-%d", i))
			}
			if r.IntN(4) == 0 {
				t["shard"] = model.LabelValue(fmt.Sprint(r.IntN(3)))
			}
			g.Targets = append(g.Targets, t)
		}
		return g
	}

	shared := make([]*targetgroup.Group, r.IntN(8))
	for i := range shared {
		shared[i] = newGroup(fmt.Sprintf("pod-%d", i))
	}
	m := map[string][]*targetgroup.Group{}
	for j := range 1 + r.IntN(6) {
		groups := []*targetgroup.Group{}
		for _, g := range shared {
			if r.IntN(3) != 0 {
				groups = append(groups, g)
			}
		}
		for i := range r.IntN(3) {
			groups = append(groups, newGroup(fmt.Sprintf("job-%d-pod-%d", j, i)))
		}
		m[fmt.Sprintf("podMonitor/ns/monitor-%d/0", j)] = groups
	}
	return m
}

// scrapedTargets is what the scrape manager makes of target groups: for each
// job, the sorted labels of every target, with target labels taking precedence
// over group labels. It doesn't depend on how the targets are grouped.
func scrapedTargets(m map[string][]*targetgroup.Group, keep func(model.LabelSet) bool) map[string][]string {
	res := make(map[string][]string, len(m))
	for job, groups := range m {
		res[job] = []string{}
		for _, g := range groups {
			for _, t := range g.Targets {
				if keep(t) {
					res[job] = append(res[job], g.Labels.Merge(t).String())
				}
			}
		}
		sort.Strings(res[job])
	}
	return res
}

func keepAll(model.LabelSet) bool { return true }

func TestFilterTargetsKeepsExactlyTheOwnedTargets(t *testing.T) {
	for seed := range uint64(300) {
		in := randomTargetSets(seed)
		for _, peers := range []uint64{1, 2, 3, 5} {
			for self := range peers {
				out := filterTargets(in, peerOfCluster(self, peers))

				want := scrapedTargets(in, func(t model.LabelSet) bool { return ownerOf(t, peers) == self })
				require.Equal(t, want, scrapedTargets(out, keepAll), "seed=%d peers=%d self=%d", seed, peers, self)
				require.Equal(t, randomTargetSets(seed), in, "filterTargets modified its input: seed=%d", seed)
			}
		}
	}
}

func TestFilterTargetsOwnsEachTargetOnceAcrossInstances(t *testing.T) {
	const peers = 3
	for seed := range uint64(300) {
		in := randomTargetSets(seed)
		all := scrapedTargets(in, keepAll)

		// Every target goes to one instance, and to the same one for every job.
		union := map[string][]string{}
		ownerOfTarget := map[string]uint64{}
		for self := range uint64(peers) {
			for job, targets := range filterTargets(in, peerOfCluster(self, peers)) {
				for _, g := range targets {
					for _, target := range g.Targets {
						if prev, ok := ownerOfTarget[target.String()]; ok {
							require.Equal(t, prev, self, "seed=%d: target %s has two owners", seed, target)
						}
						ownerOfTarget[target.String()] = self
					}
				}
				if union[job] == nil {
					union[job] = []string{}
				}
				union[job] = append(union[job], scrapedTargets(map[string][]*targetgroup.Group{job: targets}, keepAll)[job]...)
			}
		}
		for job := range union {
			sort.Strings(union[job])
		}
		require.Equal(t, all, union, "seed=%d", seed)
	}
}

func TestFilterTargets(t *testing.T) {
	ownedAddr := model.LabelSet{model.AddressLabel: "owned:80"}
	remoteAddr := model.LabelSet{model.AddressLabel: "remote:80"}
	ownedKey := shard.StringKey(nonMetaLabelString(ownedAddr))
	ownsOne := fakeCluster{Cluster: cluster.Mock(), owns: func(k shard.Key) bool { return k == ownedKey }}

	group := func(labels model.LabelSet, targets ...model.LabelSet) *targetgroup.Group {
		return &targetgroup.Group{Source: "src", Labels: labels, Targets: targets}
	}
	podLabels := model.LabelSet{"__meta_kubernetes_pod_name": "p"}

	tests := []struct {
		name    string
		cluster fakeCluster
		in      map[string][]*targetgroup.Group
		want    map[string][]string
	}{
		{
			name:    "nil input",
			cluster: ownsOne,
			in:      nil,
			want:    map[string][]string{},
		},
		{
			name:    "job without groups is kept",
			cluster: ownsOne,
			in:      map[string][]*targetgroup.Group{"job": {}},
			want:    map[string][]string{"job": {}},
		},
		{
			name:    "job that owns nothing is kept so its stale targets are dropped",
			cluster: ownsOne,
			in: map[string][]*targetgroup.Group{
				"mixed":  {group(podLabels, ownedAddr, remoteAddr)},
				"remote": {group(podLabels, remoteAddr)},
			},
			want: map[string][]string{
				"mixed":  {podLabels.Merge(ownedAddr).String()},
				"remote": {},
			},
		},
		{
			name:    "group labels and meta labels don't change ownership",
			cluster: ownsOne,
			in: map[string][]*targetgroup.Group{"job": {
				group(model.LabelSet{"team": "a"}, ownedAddr.Merge(model.LabelSet{"__meta_port": "x"})),
				group(model.LabelSet{"team": "b"}, ownedAddr),
			}},
			want: map[string][]string{"job": {
				model.LabelSet{"team": "a", model.AddressLabel: "owned:80", "__meta_port": "x"}.String(),
				model.LabelSet{"team": "b", model.AddressLabel: "owned:80"}.String(),
			}},
		},
		{
			name:    "non-meta target labels change ownership",
			cluster: ownsOne,
			in:      map[string][]*targetgroup.Group{"job": {group(nil, ownedAddr.Merge(model.LabelSet{"shard": "1"}))}},
			want:    map[string][]string{"job": {}},
		},
		{
			name:    "cluster not ready takes no targets",
			cluster: fakeCluster{Cluster: cluster.Mock(), notReady: true},
			in:      map[string][]*targetgroup.Group{"job": {group(podLabels, ownedAddr)}},
			want:    map[string][]string{},
		},
		{
			name:    "lookup error owns the target",
			cluster: fakeCluster{Cluster: cluster.Mock(), lookupErr: errors.New("no peers")},
			in:      map[string][]*targetgroup.Group{"job": {group(podLabels, remoteAddr)}},
			want:    map[string][]string{"job": {podLabels.Merge(remoteAddr).String()}},
		},
		{
			name:    "no peers owns the target",
			cluster: fakeCluster{Cluster: cluster.Mock(), noPeers: true},
			in:      map[string][]*targetgroup.Group{"job": {group(podLabels, remoteAddr)}},
			want:    map[string][]string{"job": {podLabels.Merge(remoteAddr).String()}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, scrapedTargets(filterTargets(tc.in, tc.cluster), keepAll))
		})
	}
}

// The ownership key decides which instance scrapes a target. Changing it moves
// targets between instances when a new version rolls out.
func TestNonMetaLabelString(t *testing.T) {
	require.Equal(t, `{__address__="10.0.0.1:8080", a="x\"y"}`, nonMetaLabelString(model.LabelSet{
		"a":                     `x"y`,
		model.AddressLabel:      "10.0.0.1:8080",
		"__meta_kubernetes_pod": "p",
	}))
	require.Equal(t, `{}`, nonMetaLabelString(nil))
}

// TestFilterTargetsWithScrapeManager feeds the filtered groups to a real scrape
// manager, the way crdManager.Run does, and checks which targets it runs as
// cluster ownership changes.
func TestFilterTargetsWithScrapeManager(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	reg := prometheus.NewRegistry()
	m, err := scrape.NewManager(
		&scrape.Options{DiscoveryReloadInterval: model.Duration(10 * time.Millisecond)},
		logger, nil, alloyprom.NewFanout(nil, "test", reg, labelstore.New(logger, reg)), nil, reg,
	)
	require.NoError(t, err)
	t.Cleanup(m.Stop)

	cfg, err := config.Load(`
scrape_configs:
- job_name: shared-a
  scrape_interval: 1h
- job_name: shared-b
  scrape_interval: 1h
- job_name: single
  scrape_interval: 1h
`, logger)
	require.NoError(t, err)
	require.NoError(t, m.ApplyConfig(cfg))

	ch := make(chan map[string][]*targetgroup.Group)
	go func() { _ = m.Run(ch) }()

	target := func(addr string) model.LabelSet { return model.LabelSet{model.AddressLabel: model.LabelValue(addr)} }
	pod := &targetgroup.Group{
		Source:  "pod/ns/p",
		Labels:  model.LabelSet{"__meta_kubernetes_pod_name": "p"},
		Targets: []model.LabelSet{target("127.0.0.1:1"), target("127.0.0.1:2"), target("127.0.0.1:3")},
	}
	discovered := map[string][]*targetgroup.Group{
		"shared-a": {pod},
		"shared-b": {pod},
		"single":   {{Source: "pod/ns/q", Targets: []model.LabelSet{target("127.0.0.1:9")}}},
	}

	owning := func(addrs ...string) fakeCluster {
		keys := map[shard.Key]bool{}
		for _, a := range addrs {
			keys[shard.StringKey(nonMetaLabelString(target(a)))] = true
		}
		return fakeCluster{Cluster: cluster.Mock(), owns: func(k shard.Key) bool { return keys[k] }}
	}
	active := func() map[string][]string {
		res := map[string][]string{}
		lb := labels.NewBuilder(labels.EmptyLabels())
		for job, targets := range m.TargetsActive() {
			res[job] = []string{}
			for _, t := range targets {
				res[job] = append(res[job], t.Labels(lb).Get(model.InstanceLabel))
			}
			sort.Strings(res[job])
		}
		return res
	}
	sendAndExpect := func(c fakeCluster, want map[string][]string) {
		t.Helper()
		ch <- filterTargets(discovered, c)
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			assert.Equal(ct, want, active())
		}, 5*time.Second, 10*time.Millisecond)
	}

	sendAndExpect(owning("127.0.0.1:1", "127.0.0.1:2", "127.0.0.1:9"), map[string][]string{
		"shared-a": {"127.0.0.1:1", "127.0.0.1:2"},
		"shared-b": {"127.0.0.1:1", "127.0.0.1:2"},
		"single":   {"127.0.0.1:9"},
	})
	// Targets that move to another instance stop being scraped here, also in a
	// job that is left with no targets at all.
	sendAndExpect(owning("127.0.0.1:3"), map[string][]string{
		"shared-a": {"127.0.0.1:3"},
		"shared-b": {"127.0.0.1:3"},
		"single":   {},
	})
}

// podRoleTargetSets mimics what the Prometheus discovery manager sends for
// `monitors` PodMonitors in one namespace: their SD configs are identical, so
// one provider serves all of them and every job gets the same group pointers.
// Each group holds the labels and annotations of one Pod, like the pod role.
func podRoleTargetSets(monitors, pods int) map[string][]*targetgroup.Group {
	groups := make([]*targetgroup.Group, pods)
	for p := range pods {
		ls := model.LabelSet{
			"__meta_kubernetes_namespace": "default",
			"__meta_kubernetes_pod_name":  model.LabelValue(fmt.Sprintf("pod-%d", p)),
		}
		for i := range 20 {
			ls[model.LabelName(fmt.Sprintf("__meta_kubernetes_pod_annotation_example_com_key_%d", i))] = model.LabelValue(strings.Repeat("v", 100))
		}
		groups[p] = &targetgroup.Group{
			Source: fmt.Sprintf("pod/default/pod-%d", p),
			Labels: ls,
			Targets: []model.LabelSet{
				{model.AddressLabel: model.LabelValue(fmt.Sprintf("10.0.%d.%d:8080", p/256, p%256))},
				{model.AddressLabel: model.LabelValue(fmt.Sprintf("10.0.%d.%d:9090", p/256, p%256))},
			},
		}
	}
	m := make(map[string][]*targetgroup.Group, monitors)
	for i := range monitors {
		m[fmt.Sprintf("podMonitor/default/monitor-%d/0", i)] = groups
	}
	return m
}

// TestFilterTargetsRetainedMemory checks that the memory kept alive by the
// output of filterTargets does not grow with the number of monitors that
// share the discovered groups. See https://github.com/grafana/alloy/issues/7931.
func TestFilterTargetsRetainedMemory(t *testing.T) {
	for _, tc := range []struct{ monitors, peers uint64 }{
		{monitors: 1, peers: 12},
		{monitors: 50, peers: 1},
		{monitors: 50, peers: 12},
	} {
		t.Run(fmt.Sprintf("monitors=%d/peers=%d", tc.monitors, tc.peers), func(t *testing.T) {
			before := liveHeap()
			in := podRoleTargetSets(int(tc.monitors), 200)
			inputBytes := liveHeap() - before

			out := filterTargets(in, peerOfCluster(0, tc.peers))
			outputBytes := liveHeap() - before - inputBytes
			runtime.KeepAlive(in)
			runtime.KeepAlive(out)

			t.Logf("discovered groups: %d KiB, kept alive by filterTargets: %d KiB", inputBytes/1024, outputBytes/1024)
			require.Len(t, out, int(tc.monitors))
			// The output may hold its own slices of owned targets, but not a
			// copy of the discovered labels per monitor.
			require.Less(t, outputBytes, inputBytes/4)
		})
	}
}

// liveHeap returns the bytes of reachable heap objects.
func liveHeap() int64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.HeapAlloc)
}

// BenchmarkFilterTargets measures one discovery update for PodMonitors that
// share a namespace, on one instance of a 12-instance cluster.
func BenchmarkFilterTargets(b *testing.B) {
	for _, monitors := range []int{1, 50} {
		b.Run(fmt.Sprintf("monitors=%d", monitors), func(b *testing.B) {
			in := podRoleTargetSets(monitors, 200)
			c := peerOfCluster(0, 12)
			b.ReportAllocs()
			for b.Loop() {
				filterTargets(in, c)
			}
		})
	}
}
