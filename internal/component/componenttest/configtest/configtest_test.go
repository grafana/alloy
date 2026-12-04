package configtest

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnsetUpstream(t *testing.T) {
	set := map[string]bool{}
	settingPaths(map[string]any{
		"endpoint": "a",
		"headers":  map[string]any{"x": "y"},
		"tls":      map[string]any{"insecure": true},
	}, "", set)

	upstream := map[string]bool{}
	settingPaths(map[string]any{
		"endpoint": "a",
		"headers":  map[string]any{"x": "y"},
		"tls": map[string]any{
			"insecure": true,
			"ca_file":  "", // Not set by any file.
		},
		"auth":   map[string]any{"authenticator": ""}, // Below a NotInAlloy path.
		"dialer": map[string]any{"timeout": 0},        // Not set by any file.
	}, "", upstream)

	require.Equal(t,
		[]string{"dialer", "dialer.timeout", "tls.ca_file"},
		unsetUpstream(set, upstream, map[string]string{"auth": "not supported"}),
	)
}

func TestRemoveEach(t *testing.T) {
	conf := map[string]any{
		"name":     "a",
		"endpoint": []any{map[string]any{"url": "u"}, map[string]any{"url": "v"}},
		"wal":      map[string]any{"enabled": true},
	}
	want := map[string]any{
		"name":     "a",
		"endpoint": []any{map[string]any{"url": "u"}, map[string]any{"url": "v"}},
		"wal":      map[string]any{"enabled": true},
	}

	var tried []string
	removeEach(conf, "", func(path string) {
		tried = append(tried, path)
	})

	// Each element of a list of blocks is tried under the same path.
	require.Equal(t, []string{"endpoint", "endpoint.url", "endpoint.url", "name", "wal", "wal.enabled"}, tried)
	// Every setting is put back.
	require.Equal(t, want, conf)
}
