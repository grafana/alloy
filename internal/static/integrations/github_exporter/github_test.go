package github_exporter

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"
	"gopkg.in/yaml.v2"

	"github.com/grafana/alloy/internal/static/config"
	"github.com/grafana/alloy/internal/util"
)

func TestConfig_SecretGithub(t *testing.T) {
	stringCfg := `
prometheus:
  wal_directory: /tmp/agent
integrations:
  github_exporter:
    enabled: true
    api_token: secret_api`
	config.CheckSecret(t, stringCfg, "secret_api")
}

func TestConfig_GitHubApp(t *testing.T) {
	yamlCfg := `
api_url: https://api.github.com
repositories:
  - grafana/alloy
github_app_id: 123456
github_app_installation_id: 789012
github_app_key_path: /etc/github-app-key.pem
github_rate_limit: 10000
`
	var cfg Config
	err := yaml.Unmarshal([]byte(yamlCfg), &cfg)
	require.NoError(t, err)
	require.Equal(t, "https://api.github.com", cfg.APIURL)
	require.Equal(t, []string{"grafana/alloy"}, cfg.Repositories)
	require.Equal(t, int64(123456), cfg.GitHubAppID)
	require.Equal(t, int64(789012), cfg.GitHubAppInstallationID)
	require.Equal(t, "/etc/github-app-key.pem", cfg.GitHubAppKeyPath)
	require.Equal(t, 10000.0, cfg.GitHubRateLimit)
}

func TestConfig_DefaultValues(t *testing.T) {
	yamlCfg := `
repositories:
  - grafana/alloy
`
	var cfg Config
	err := yaml.Unmarshal([]byte(yamlCfg), &cfg)
	require.NoError(t, err)
	require.Equal(t, DefaultConfig.APIURL, cfg.APIURL)
	require.Equal(t, DefaultConfig.GitHubRateLimit, cfg.GitHubRateLimit)
}

func TestConfig_MutuallyExclusiveAuth(t *testing.T) {
	yamlCfg := `
api_url: https://api.github.com
repositories:
  - grafana/alloy
api_token: my-token
github_app_id: 123456
github_app_installation_id: 789012
github_app_key_path: /etc/github-app-key.pem
`
	var cfg Config
	err := yaml.Unmarshal([]byte(yamlCfg), &cfg)
	require.NoError(t, err)

	// The New function should return an error when both auth methods are configured
	_, err = New(util.TestAlloyLogger(t).Slog(), &cfg)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot use both token authentication and GitHub App authentication")
}

// fakeGitHub serves the parts of the GitHub API the exporter calls for a
// single repository, grafana/alloy. Its releases span two pages.
type fakeGitHub struct {
	t *testing.T
	// wantAuth is the Authorization header every API request must carry.
	// When empty, the request must carry the token minted most recently for
	// the GitHub App installation.
	wantAuth     string
	tokensMinted atomic.Int32
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v3")

	if r.Method == http.MethodPost && path == "/app/installations/789012/access_tokens" {
		n := f.tokensMinted.Add(1)
		// The token is already expired, so the exporter has to keep minting
		// new ones.
		writeJSON(w, map[string]any{
			"token":      fmt.Sprintf("installation-token-%d", n),
			"expires_at": time.Now().Add(-time.Minute).Format(time.RFC3339),
		})
		return
	}

	wantAuth := f.wantAuth
	if wantAuth == "" {
		wantAuth = fmt.Sprintf("token installation-token-%d", f.tokensMinted.Load())
	}
	if got := r.Header.Get("Authorization"); got != wantAuth {
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
		return
	}

	switch path {
	case "/repos/grafana/alloy":
		writeJSON(w, map[string]any{
			"name":             "alloy",
			"owner":            map[string]any{"login": "grafana"},
			"stargazers_count": 42,
		})
	case "/repos/grafana/alloy/releases":
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, []any{release("v1.0.0", "alloy-linux-amd64", 7)})
			return
		}
		next := *r.URL
		next.Host = r.Host
		next.Scheme = "http"
		q := next.Query()
		q.Set("page", "2")
		next.RawQuery = q.Encode()
		w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="next"`, next.String()))
		writeJSON(w, []any{release("v1.1.0", "alloy-linux-amd64", 3)})
	case "/repos/grafana/alloy/pulls":
		writeJSON(w, []any{})
	case "/rate_limit":
		writeJSON(w, map[string]any{
			"resources": map[string]any{
				"core": map[string]any{"limit": 5000, "remaining": 4999, "reset": 1700000000},
			},
		})
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}
}

func release(tag, asset string, downloads int) map[string]any {
	return map[string]any{
		"name":     tag,
		"tag_name": tag,
		"assets": []any{map[string]any{
			"name":           asset,
			"download_count": downloads,
			"created_at":     "2024-01-01T00:00:00Z",
		}},
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func TestNew_CollectsMetrics(t *testing.T) {
	dir := t.TempDir()

	tokenFile := filepath.Join(dir, "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("file-token\n"), 0o600))

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keyFile := filepath.Join(dir, "app-key.pem")
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))

	tests := []struct {
		name     string
		cfg      Config
		wantAuth string
		// wantGitHubApp is true when the exporter must mint GitHub App
		// installation tokens and replace them once they expire.
		wantGitHubApp bool
	}{
		{
			name:     "api token",
			cfg:      Config{APIToken: "secret-token"},
			wantAuth: "Bearer secret-token",
		},
		{
			name:     "api token file",
			cfg:      Config{APITokenFile: tokenFile},
			wantAuth: "Bearer file-token",
		},
		{
			// Regression test for https://github.com/grafana/alloy/issues/6323:
			// an expired installation token must be replaced, not used forever.
			name: "github app",
			cfg: Config{
				GitHubAppID:             123456,
				GitHubAppInstallationID: 789012,
				GitHubAppKeyPath:        keyFile,
				GitHubRateLimit:         DefaultConfig.GitHubRateLimit,
			},
			wantGitHubApp: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeGitHub{t: t, wantAuth: tt.wantAuth}
			srv := httptest.NewServer(fake)
			defer srv.Close()

			cfg := tt.cfg
			cfg.APIURL = srv.URL
			cfg.Repositories = []string{"grafana/alloy"}

			integration, err := New(util.TestAlloyLogger(t).Slog(), &cfg)
			require.NoError(t, err)
			handler, err := integration.MetricsHandler()
			require.NoError(t, err)

			for range 2 {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
				body := rec.Body.String()

				require.Contains(t, body, `github_repo_stars{archived="false",fork="false",language="",license="",private="false",repo="alloy",user="grafana"} 42`)
				// Regression test for https://github.com/grafana/alloy/issues/236:
				// releases beyond the first page must be reported too.
				require.Contains(t, body, `github_repo_release_downloads{created_at="2024-01-01T00:00:00Z",name="alloy-linux-amd64",release="v1.1.0",repo="alloy",tag="v1.1.0",user="grafana"} 3`)
				require.Contains(t, body, `github_repo_release_downloads{created_at="2024-01-01T00:00:00Z",name="alloy-linux-amd64",release="v1.0.0",repo="alloy",tag="v1.0.0",user="grafana"} 7`)
				require.Contains(t, body, `github_rate_remaining{resource="core"} 4999`)
			}
			if tt.wantGitHubApp {
				require.Greater(t, fake.tokensMinted.Load(), int32(1))
			} else {
				require.Zero(t, fake.tokensMinted.Load())
			}
		})
	}
}
