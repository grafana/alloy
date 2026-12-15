package docker

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/moby/moby/client"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component"
	types "github.com/grafana/alloy/internal/component/common/config"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokitest"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/component/loki/source/docker/dockertest"
	"github.com/grafana/alloy/internal/component/loki/source/internal/positions"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
)

func TestComponent(t *testing.T) {
	// Use host that works on all platforms (including Windows).
	var cfg = `
		host       = "tcp://127.0.0.1:9375"
		targets    = []
		forward_to = []
	`

	var args Arguments
	err := syntax.Unmarshal([]byte(cfg), &args)
	require.NoError(t, err)

	ctrl, err := componenttest.NewControllerFromID(util.TestLogger(t), "loki.source.docker")
	require.NoError(t, err)

	go func() {
		err := ctrl.Run(t.Context(), args)
		require.NoError(t, err)
	}()

	require.NoError(t, ctrl.WaitRunning(time.Minute))
}

func TestComponentDuplicateTargets(t *testing.T) {
	// Use host that works on all platforms (including Windows).
	var cfg = `
		host       = "tcp://127.0.0.1:9376"
		targets    = [
			{__meta_docker_container_id = "foo", __meta_docker_port_private = "8080"},
			{__meta_docker_container_id = "foo", __meta_docker_port_private = "8081"},
		]
		forward_to = []
	`

	var args Arguments
	err := syntax.Unmarshal([]byte(cfg), &args)
	require.NoError(t, err)

	ctrl, err := componenttest.NewControllerFromID(util.TestLogger(t), "loki.source.docker")
	require.NoError(t, err)

	go func() {
		err := ctrl.Run(t.Context(), args)
		require.NoError(t, err)
	}()

	require.NoError(t, ctrl.WaitRunning(time.Minute))

	cmp, err := New(component.Options{
		ID:         "loki.source.docker.test",
		Logger:     logging.NewSlogNop(),
		Registerer: prometheus.NewRegistry(),
		DataPath:   t.TempDir(),
	}, args)
	require.NoError(t, err)

	require.Equal(t, 1, cmp.scheduler.Len())
	for s := range cmp.scheduler.Sources() {
		ss := s.(*tailer)
		require.Equal(t, "{__meta_docker_container_id=\"foo\", __meta_docker_port_private=\"8080\"}", ss.labelsStr)
	}

	var newCfg = `
		host       = "tcp://127.0.0.1:9376"
		targets    = [
			{__meta_docker_container_id = "foo", __meta_docker_port_private = "8081"},
			{__meta_docker_container_id = "foo", __meta_docker_port_private = "8080"},
		]
		forward_to = []
	`
	err = syntax.Unmarshal([]byte(newCfg), &args)
	require.NoError(t, err)
	cmp.Update(args)
	// Although the order of the targets changed, the filtered target stays the same.
	require.Equal(t, 1, cmp.scheduler.Len())
	for s := range cmp.scheduler.Sources() {
		ss := s.(*tailer)
		require.Equal(t, "{__meta_docker_container_id=\"foo\", __meta_docker_port_private=\"8080\"}", ss.labelsStr)
	}
}

func TestComponentUpdateDoesNotReread(t *testing.T) {
	lokitest.TestV1(t, func(t *testing.T, env lokitest.Env) {
		base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

		server := dockertest.NewServer(t)
		server.AddContainer("flog")
		server.Log("flog", base, "line 1")
		server.Log("flog", base.Add(time.Second), "line 2")
		server.Log("flog", base.Add(2*time.Second), "line 3")

		recv := env.NewReceiver(t)

		args := GetDefaultArguments()
		args.Host = server.URL
		args.Targets = []discovery.Target{discovery.NewTargetFromMap(map[string]string{dockerLabelContainerID: "flog"})}
		args.ForwardTo = []loki.LogsReceiver{recv}

		ctrl, _ := env.Run(t, "loki.source.docker", args)

		require.Equal(t, []string{"line 1", "line 2", "line 3"}, entryLines(recv.Next(t, 3)))

		c, err := ctrl.GetComponent()
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			pos, err := c.(*Component).posFile.Get(positions.CursorKey("flog"), `{__meta_docker_container_id="flog"}`)
			return err == nil && pos == base.Add(2*time.Second).Unix()
		}, 5*time.Second, 10*time.Millisecond)

		// Changing relabel rules recreates all tailers.
		args.RelabelRules = alloy_relabel.Rules{{Action: alloy_relabel.Drop, Regex: mustNewRegexp(t, "f(.*)")}}
		require.NoError(t, ctrl.Update(args))

		server.Log("flog", base.Add(3*time.Second), "line 4")

		// FIXME(kalleep): positions are whole seconds, so resuming re-sends every
		// line from the last read second. See https://github.com/grafana/alloy/issues/6954.
		require.Equal(t, []string{"line 3", "line 4"}, entryLines(recv.Next(t, 2)))
	})
}

func TestComponentStopWhileBlocked(t *testing.T) {
	lokitest.TestV1(t, func(t *testing.T, env lokitest.Env) {
		base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

		server := dockertest.NewServer(t)
		server.AddContainer("flog")
		server.Log("flog", base, "line 1")
		server.Log("flog", base.Add(time.Second), "line 2")

		recv := env.NewReceiver(t)

		args := GetDefaultArguments()
		args.Host = server.URL
		args.Targets = []discovery.Target{discovery.NewTargetFromMap(map[string]string{dockerLabelContainerID: "flog"})}
		args.ForwardTo = []loki.LogsReceiver{recv}

		ctrl, stop := env.Run(t, "loki.source.docker", args)

		require.Equal(t, []string{"line 1", "line 2"}, entryLines(recv.Next(t, 2)))

		// The receiver holds back the next lines, so the tailer blocks forwarding them.
		recv.Pause()
		server.Log("flog", base.Add(2*time.Second), "line 3")
		server.Log("flog", base.Add(3*time.Second), "line 4")
		server.Log("flog", base.Add(4*time.Second), "line 5")

		c, err := ctrl.GetComponent()
		require.NoError(t, err)
		posFile := c.(*Component).posFile
		key := `{__meta_docker_container_id="flog"}`

		// Wait until line 3 has been handed off. The tailer is then blocked
		// forwarding a later line.
		require.Eventually(t, func() bool {
			pos, err := posFile.Get(positions.CursorKey("flog"), key)
			return err == nil && pos >= base.Add(2*time.Second).Unix()
		}, 5*time.Second, 10*time.Millisecond)

		// Stopping waits for the component to exit, so it would hang if the
		// tailer kept waiting to forward.
		stop()

		// Line 5 can never be handed off while the receiver is paused, so the
		// position must not reach it.
		pos, err := posFile.Get(positions.CursorKey("flog"), key)
		require.NoError(t, err)
		require.Less(t, pos, base.Add(4*time.Second).Unix())
	})
}

type pruningClient struct {
	client.APIClient
	lists atomic.Int32
}

func (c *pruningClient) ContainerList(context.Context, client.ContainerListOptions) (client.ContainerListResult, error) {
	c.lists.Add(1)
	return client.ContainerListResult{}, nil
}

func TestComponentPruningInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		args := GetDefaultArguments()
		args.Host = "tcp://127.0.0.1:9375"
		cmp, err := New(component.Options{
			Logger: logging.NewSlogNop(), Registerer: prometheus.NewRegistry(), DataPath: t.TempDir(),
		}, args)
		require.NoError(t, err)
		docker := &pruningClient{APIClient: cmp.client}
		cmp.client = docker

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- cmp.Run(ctx) }()
		synctest.Wait()
		assert.Zero(t, docker.lists.Load())
		time.Sleep(5*time.Minute - time.Nanosecond)
		synctest.Wait()
		assert.Zero(t, docker.lists.Load())
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		assert.EqualValues(t, 1, docker.lists.Load())
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		assert.EqualValues(t, 2, docker.lists.Load())
		cancel()
		require.NoError(t, <-done)
	})
}

func TestComponentPrunesPersistedPositions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		listFail bool
	}{
		{name: "successful list"},
		{name: "failed list", listFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := dockertest.NewServer(t)
			const stoppedID, removedID = "stopped-id", "removed-id"
			server.AddContainer(stoppedID)
			server.Stop(stoppedID, time.Now())
			if tc.listFail {
				server.FailList()
			}

			dataPath := t.TempDir()
			cfg := positions.Config{Path: filepath.Join(dataPath, "positions.yml")}
			logger := logging.NewSlogNop()
			seed, err := positions.New(logger, cfg)
			require.NoError(t, err)
			retainedKeys := []string{positions.CursorKey(stoppedID), "/file"}
			for _, key := range append(retainedKeys, positions.CursorKey(removedID)) {
				seed.Put(key, "{job=\"one\"}", 42)
			}
			seed.Put(positions.CursorKey(removedID), "{job=\"two\"}", 43)
			seed.Stop()

			args := GetDefaultArguments()
			args.Host = server.URL
			cmp, err := New(component.Options{
				Logger: logger, Registerer: prometheus.NewRegistry(), DataPath: dataPath,
			}, args)
			require.NoError(t, err)
			cmp.prunePositions(t.Context())
			cmp.posFile.Stop()
			assert.Equal(t, 1, server.ListCalls())

			persisted, err := positions.New(logger, cfg)
			require.NoError(t, err)
			t.Cleanup(persisted.Stop)
			for _, key := range retainedKeys {
				assert.Equal(t, "42", persisted.GetString(key, "{job=\"one\"}"), key)
			}
			if tc.listFail {
				assert.Equal(t, "42", persisted.GetString(positions.CursorKey(removedID), "{job=\"one\"}"))
				assert.Equal(t, "43", persisted.GetString(positions.CursorKey(removedID), "{job=\"two\"}"))
			} else {
				assert.Empty(t, persisted.GetString(positions.CursorKey(removedID), "{job=\"one\"}"))
				assert.Empty(t, persisted.GetString(positions.CursorKey(removedID), "{job=\"two\"}"))
			}
		})
	}
}

func TestComponentPrunesPositionsAfterHostChanges(t *testing.T) {
	serverA, serverB := dockertest.NewServer(t), dockertest.NewServer(t)
	idA, idB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	serverA.AddContainer(idA)
	serverA.Stop(idA, time.Now())
	serverB.AddContainer(idB)
	serverB.Stop(idB, time.Now())

	args := GetDefaultArguments()
	args.Host = serverA.URL
	cmp, err := New(component.Options{
		Logger: logging.NewSlogNop(), Registerer: prometheus.NewRegistry(), DataPath: t.TempDir(),
	}, args)
	require.NoError(t, err)
	t.Cleanup(cmp.posFile.Stop)

	const labels = `{job="docker"}`
	keyA, keyB := positions.CursorKey(idA), positions.CursorKey(idB)
	orphan := positions.CursorKey(strings.Repeat("c", 64))
	cmp.posFile.Put(keyA, labels, 42)
	cmp.posFile.Put(orphan, labels, 43)
	cmp.prunePositions(t.Context())
	assert.Equal(t, "42", cmp.posFile.GetString(keyA, labels))
	assert.Empty(t, cmp.posFile.GetString(orphan, labels), "initial host should prune orphaned positions")

	args.Host = serverB.URL
	require.NoError(t, cmp.Update(args))
	cmp.posFile.Put(keyB, labels, 44)
	cmp.prunePositions(t.Context())
	assert.Empty(t, cmp.posFile.GetString(keyA, labels), "sweep on B should prune A's checkpoint")
	assert.Equal(t, "44", cmp.posFile.GetString(keyB, labels))

	args.Host = serverA.URL
	require.NoError(t, cmp.Update(args))
	cmp.prunePositions(t.Context())
	assert.Empty(t, cmp.posFile.GetString(keyB, labels), "sweep back on A should prune B's checkpoint")
}

func TestComponentPrunesUsingCurrentContainerList(t *testing.T) {
	for _, change := range []string{"target scheduled during listing", "host change", "cancellation"} {
		t.Run(change, func(t *testing.T) {
			server := dockertest.NewServer(t)
			args := GetDefaultArguments()
			args.Host = server.URL
			cmp, err := New(component.Options{
				Logger: logging.NewSlogNop(), Registerer: prometheus.NewRegistry(), DataPath: t.TempDir(),
			}, args)
			require.NoError(t, err)

			listStarted := make(chan struct{})
			releaseList := make(chan struct{})
			release := sync.OnceFunc(func() { close(releaseList) })
			cmp.client = &blockingListClient{APIClient: cmp.client, started: listStarted, release: releaseList}

			id := strings.Repeat("a", 64)
			server.AddContainer(id)
			key := positions.CursorKey(id)
			target := discovery.NewTargetFromMap(map[string]string{dockerLabelContainerID: id})
			labels := target.LabelSet().String()
			const unscheduledLabels = `{job="old"}`
			cmp.posFile.Put(key, labels, 42)
			cmp.posFile.Put(key, unscheduledLabels, 43)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				cmp.prunePositions(ctx)
			}()
			t.Cleanup(func() {
				release()
				<-done
				cmp.scheduler.Stop()
				cmp.posFile.Stop()
			})
			select {
			case <-listStarted:
			case <-time.After(5 * time.Second):
				t.Fatal("container list did not start")
			}

			switch change {
			case "target scheduled during listing":
				args.Targets = []discovery.Target{target}
				require.NoError(t, cmp.Update(args))
			case "host change":
				args.Host = dockertest.NewServer(t).URL
				updated := make(chan error, 1)
				go func() { updated <- cmp.Update(args) }()
				select {
				case err := <-updated:
					require.NoError(t, err)
				case <-time.After(5 * time.Second):
					t.Fatal("host update was blocked by the list request")
				}
			case "cancellation":
				cancel()
			}
			release()
			<-done

			assert.Equal(t, "42", cmp.posFile.GetString(key, labels))
			if change == "target scheduled during listing" {
				assert.Empty(t, cmp.posFile.GetString(key, unscheduledLabels))
			} else {
				assert.Equal(t, "43", cmp.posFile.GetString(key, unscheduledLabels))
			}
		})
	}
}

type blockingListClient struct {
	client.APIClient
	started chan<- struct{}
	release <-chan struct{}
}

func (c *blockingListClient) ContainerList(context.Context, client.ContainerListOptions) (client.ContainerListResult, error) {
	close(c.started)
	// Return a successful list even if the caller has already canceled.
	<-c.release
	return client.ContainerListResult{}, nil
}

func TestRequiresReset(t *testing.T) {
	tests := []struct {
		desc     string
		a, b     Arguments
		expected bool
	}{
		{
			desc:     "both zero",
			a:        Arguments{},
			b:        Arguments{},
			expected: false,
		},
		{
			desc:     "two defaults",
			a:        GetDefaultArguments(),
			b:        GetDefaultArguments(),
			expected: false,
		},
		{
			desc: "all fields set and identical",
			a: Arguments{
				Host:             "tcp://127.0.0.1:9375",
				RelabelRules:     alloy_relabel.Rules{{Action: alloy_relabel.Drop, TargetLabel: "foo", Regex: mustNewRegexp(t, "f(.*)")}},
				HTTPClientConfig: &types.HTTPClientConfig{BasicAuth: &types.BasicAuth{Username: "user", Password: "password"}},
			},
			b: Arguments{
				Host:             "tcp://127.0.0.1:9375",
				RelabelRules:     alloy_relabel.Rules{{Action: alloy_relabel.Drop, TargetLabel: "foo", Regex: mustNewRegexp(t, "f(.*)")}},
				HTTPClientConfig: &types.HTTPClientConfig{BasicAuth: &types.BasicAuth{Username: "user", Password: "password"}},
			},
			expected: false,
		},
		{
			desc:     "different relabel rule",
			a:        Arguments{RelabelRules: alloy_relabel.Rules{{Action: alloy_relabel.Drop, Regex: mustNewRegexp(t, "f(.*)")}}},
			b:        Arguments{RelabelRules: alloy_relabel.Rules{{Action: alloy_relabel.Drop, Regex: mustNewRegexp(t, ".*")}}},
			expected: true,
		},
		{
			desc:     "different host",
			a:        Arguments{Host: "tcp://127.0.0.1:9375"},
			b:        Arguments{Host: "tcp://127.0.0.1:9376"},
			expected: true,
		},
		{
			desc:     "different refresh interval",
			a:        Arguments{RefreshInterval: time.Minute},
			b:        Arguments{RefreshInterval: 2 * time.Minute},
			expected: false,
		},
		{
			desc:     "different targets",
			a:        Arguments{Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{"__meta_docker_container_id": "foo"})}},
			b:        Arguments{Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{"__meta_docker_container_id": "bar"})}},
			expected: false,
		},
		{
			desc:     "different labels",
			a:        Arguments{Labels: map[string]string{"env": "dev"}},
			b:        Arguments{Labels: map[string]string{"env": "prod"}},
			expected: false,
		},

		{
			desc:     "unset and default http client config",
			a:        Arguments{HTTPClientConfig: nil},
			b:        Arguments{HTTPClientConfig: types.CloneDefaultHTTPClientConfig()},
			expected: true,
		},
		{
			desc:     "different bearer token",
			a:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{BearerToken: "token"}},
			b:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{BearerToken: "other-token"}},
			expected: true,
		},
		{
			desc:     "unset and set basic auth",
			a:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{}},
			b:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{BasicAuth: &types.BasicAuth{Username: "user"}}},
			expected: true,
		},
		{
			desc:     "reordered oauth2 scopes",
			a:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{OAuth2: &types.OAuth2Config{Scopes: []string{"scope1", "scope2"}}}},
			b:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{OAuth2: &types.OAuth2Config{Scopes: []string{"scope2", "scope1"}}}},
			expected: true,
		},
		{
			desc:     "different oauth2 endpoint params",
			a:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{OAuth2: &types.OAuth2Config{EndpointParams: map[string]string{"param1": "value1"}}}},
			b:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{OAuth2: &types.OAuth2Config{EndpointParams: map[string]string{"param1": "value2"}}}},
			expected: true,
		},
		{
			desc:     "different tls config",
			a:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{TLSConfig: types.TLSConfig{CAFile: "/path/to/file.ca"}}},
			b:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{TLSConfig: types.TLSConfig{CAFile: "/other/path/to/file.ca"}}},
			expected: true,
		},
		{
			desc:     "same proxy url",
			a:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{ProxyConfig: &types.ProxyConfig{ProxyURL: mustParseURL(t, "http://0.0.0.0:11111")}}},
			b:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{ProxyConfig: &types.ProxyConfig{ProxyURL: mustParseURL(t, "http://0.0.0.0:11111")}}},
			expected: false,
		},
		{
			desc:     "different proxy url",
			a:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{ProxyConfig: &types.ProxyConfig{ProxyURL: mustParseURL(t, "http://0.0.0.0:11111")}}},
			b:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{ProxyConfig: &types.ProxyConfig{ProxyURL: mustParseURL(t, "http://0.0.0.0:22222")}}},
			expected: true,
		},
		{
			desc:     "different http header value",
			a:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{HTTPHeaders: &types.Headers{Headers: map[string][]alloytypes.Secret{"X-Test": {"value"}}}}},
			b:        Arguments{HTTPClientConfig: &types.HTTPClientConfig{HTTPHeaders: &types.Headers{Headers: map[string][]alloytypes.Secret{"X-Test": {"other-value"}}}}},
			expected: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			require.Equal(t, tc.expected, requiresReset(tc.a, tc.b))
			require.Equal(t, tc.expected, requiresReset(tc.b, tc.a))
		})
	}
}

func mustParseURL(t *testing.T, s string) types.URL {
	t.Helper()

	u, err := url.Parse(s)
	require.NoError(t, err)
	return types.URL{URL: u}
}

func mustNewRegexp(t *testing.T, s string) alloy_relabel.Regexp {
	t.Helper()

	var re alloy_relabel.Regexp
	require.NoError(t, re.UnmarshalText([]byte(s)))
	return re
}

func entryLines(entries []loki.Entry) []string {
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		lines = append(lines, e.Line)
	}
	return lines
}
