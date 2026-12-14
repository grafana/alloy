package prometheusoperatorclustering

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/integration-tests/k8s/deps"
	"github.com/grafana/alloy/integration-tests/k8s/harness"
)

const (
	release = "alloy-test-prometheus-operator-clustering"
	// Two PodMonitors and one ServiceMonitor select every prom-gen pod.
	promGenReplicas = 8
	monitors        = 3
	wantTargets     = promGenReplicas * monitors

	// Targets are scraped every 5s, so a series with no sample in this window
	// is no longer scraped by that instance.
	freshness = "20"
	// Covers the cluster rebalancing after a scale up.
	convergeTimeout = 3 * time.Minute
)

func TestPrometheusOperatorClustering(t *testing.T) {
	ns := deps.NewNamespace(deps.NamespaceOptions{
		Name:   "test-prometheus-operator-clustering",
		Labels: map[string]string{"alloy-integration-test": "true"},
	})
	promOp := deps.NewPrometheusOperator(deps.PrometheusOperatorOptions{})
	mimir := deps.NewMimir(deps.MimirOptions{Namespace: ns.Name()})
	workloads := deps.NewCustomWorkloads(deps.CustomWorkloadsOptions{
		Path: "./config/workloads.yaml",
		Vars: map[string]string{
			"NAMESPACE":         ns.Name(),
			"PROM_GEN_REPLICAS": strconv.Itoa(promGenReplicas),
		},
	})
	alloy := deps.NewAlloy(deps.AlloyOptions{
		Namespace:  ns.Name(),
		Release:    release,
		ConfigPath: "./config/config.alloy",
		ValuesPath: "./config/alloy-values.yaml",
	})
	harness.Setup(t, harness.Options{
		Dependencies: []harness.Dependency{ns, promOp, workloads, mimir, alloy},
	})

	assertEachTargetScrapedOnce(t, mimir, 3)

	// New instances take targets from the existing ones.
	scale(t, ns.Name(), 5)
	assertEachTargetScrapedOnce(t, mimir, 5)

	// The remaining instances take over the targets of the removed ones.
	scale(t, ns.Name(), 3)
	assertEachTargetScrapedOnce(t, mimir, 3)
}

func scale(t *testing.T, namespace string, replicas int) {
	t.Helper()
	require.NoError(t, harness.RunCommand("kubectl", "--namespace", namespace,
		"scale", "statefulset", release, "--replicas="+strconv.Itoa(replicas)))
	require.NoError(t, harness.RunCommand("kubectl", "--namespace", namespace,
		"rollout", "status", "statefulset", release, "--timeout=5m"))
}

// assertEachTargetScrapedOnce waits until every target is scraped by exactly
// one Alloy instance, and the targets are spread over the given number of
// instances, give or take one that owns none. After a scale up, that shows
// the new instances took over targets. After a scale down, it shows the
// removed instances stopped scraping.
func assertEachTargetScrapedOnce(t *testing.T, mimir *deps.Mimir, instances int) {
	t.Helper()
	query := `timestamp(up{alloy_test_name="operator-clustering"}) > time() - ` + freshness

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		scrapers := map[string][]string{} // target -> instances scraping it
		for _, s := range mimir.QuerySamples(c, query) {
			target := fmt.Sprintf("%s/%s", s.Labels["job"], s.Labels["instance"])
			scrapers[target] = append(scrapers[target], s.Labels["scraper"])
		}

		require.Lenf(c, scrapers, wantTargets, "scraped targets: %v", scrapers)
		used := map[string]struct{}{}
		for target, by := range scrapers {
			require.Lenf(c, by, 1, "target %s is scraped by %v", target, by)
			used[by[0]] = struct{}{}
		}
		// At most one instance may own no targets. With 24 targets, the chance
		// that two of them own none is below 1e-4, so this does not flake.
		require.GreaterOrEqualf(c, len(used), instances-1, "targets are spread over %v", used)
		require.LessOrEqualf(c, len(used), instances, "targets are spread over %v", used)
	}, convergeTimeout, time.Second)
}
