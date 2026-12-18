package github_exporter

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"

	gh_config "github.com/githubexporter/github-exporter/config"
	"github.com/githubexporter/github-exporter/exporter"
	config_util "github.com/prometheus/common/config"

	"github.com/grafana/alloy/internal/static/integrations"
	integrations_v2 "github.com/grafana/alloy/internal/static/integrations/v2"
	"github.com/grafana/alloy/internal/static/integrations/v2/metricsutils"
)

// DefaultConfig holds the default settings for the github_exporter integration
var DefaultConfig = Config{
	APIURL:          "https://api.github.com",
	GitHubRateLimit: 15000,
}

// Config controls github_exporter
type Config struct {
	// URL for the GitHub API
	APIURL string `yaml:"api_url,omitempty"`

	// A list of GitHub repositories for which to collect metrics.
	Repositories []string `yaml:"repositories,omitempty"`

	// A list of GitHub organizations for which to collect metrics.
	Organizations []string `yaml:"organizations,omitempty"`

	// A list of GitHub users for which to collect metrics.
	Users []string `yaml:"users,omitempty"`

	// A GitHub authentication token that allows the API to be queried more often.
	APIToken config_util.Secret `yaml:"api_token,omitempty"`

	// A path to a file containing a GitHub authentication token that allows the API to be queried more often. If supplied, this supersedes `api_token`
	APITokenFile string `yaml:"api_token_file,omitempty"`

	// The path to the GitHub App private key.
	GitHubAppKeyPath string `yaml:"github_app_key_path,omitempty"`

	// The App ID of the GitHub App.
	GitHubAppID int64 `yaml:"github_app_id,omitempty"`

	// The Installation ID of the GitHub App.
	GitHubAppInstallationID int64 `yaml:"github_app_installation_id,omitempty"`

	// The rate limit threshold for GitHub App authentication. Default is 15,000.
	GitHubRateLimit float64 `yaml:"github_rate_limit,omitempty"`
}

// UnmarshalYAML implements yaml.Unmarshaler for Config
func (c *Config) UnmarshalYAML(unmarshal func(any) error) error {
	*c = DefaultConfig

	type plain Config
	return unmarshal((*plain)(c))
}

// Name returns the name of the integration that this config represents.
func (c *Config) Name() string {
	return "github_exporter"
}

// InstanceKey returns the hostname:port of the GitHub API server.
func (c *Config) InstanceKey(_ string) (string, error) {
	u, err := url.Parse(c.APIURL)
	if err != nil {
		return "", fmt.Errorf("could not parse url: %w", err)
	}
	return u.Host, nil
}

// NewIntegration creates a new github_exporter
func (c *Config) NewIntegration(l *slog.Logger) (integrations.Integration, error) {
	return New(l, c)
}

func init() {
	integrations.RegisterIntegration(&Config{})
	integrations_v2.RegisterLegacy(&Config{}, integrations_v2.TypeMultiplex, metricsutils.NewNamedShim("github"))
}

// New creates a new github_exporter integration.
func New(logger *slog.Logger, c *Config) (integrations.Integration, error) {
	apiURL, err := url.Parse(c.APIURL)
	if err != nil {
		logger.Error("api url is invalid", "err", err)
		return nil, err
	}

	// The upstream exporter normally fills in these defaults from environment
	// variables. Set them explicitly, since some zero values (like a
	// concurrency of 0) would stop the exporter from collecting anything.
	conf := gh_config.Config{
		APIURL:                   apiURL,
		Repositories:             c.Repositories,
		Organisations:            c.Organizations,
		Users:                    c.Users,
		GitHubResultsPerPage:     100,
		GitHubRateLimitEnabled:   true,
		FetchRepoReleasesEnabled: true,
		FetchOrgsConcurrency:     1,
		FetchOrgReposConcurrency: 1,
		FetchReposConcurrency:    1,
		FetchUsersConcurrency:    1,
	}

	// Determine authentication method and validate
	hasTokenAuth := c.APIToken != "" || c.APITokenFile != ""
	hasGitHubAppAuth := c.GitHubAppID != 0 && c.GitHubAppInstallationID != 0 && c.GitHubAppKeyPath != ""

	if hasTokenAuth && hasGitHubAppAuth {
		err := fmt.Errorf("cannot use both token authentication and GitHub App authentication")
		return nil, err
	}

	switch {
	case hasGitHubAppAuth:
		logger.Debug("github authentication method", "method", "GitHub App")
		conf.GitHubApp = true
		conf.GitHubAppConfig = &gh_config.GitHubAppConfig{
			GitHubAppKeyPath:        c.GitHubAppKeyPath,
			GitHubAppID:             c.GitHubAppID,
			GitHubAppInstallationID: c.GitHubAppInstallationID,
		}
		// The threshold only applies to GitHub App authentication. With token
		// authentication the exporter can't refresh the token, and would log a
		// warning on every scrape.
		conf.GitHubRateLimit = c.GitHubRateLimit
	case c.APIToken != "":
		logger.Debug("github authentication method", "method", "API Token")
		conf.GithubToken = string(c.APIToken)
	case c.APITokenFile != "":
		logger.Debug("github authentication method", "method", "API Token File")
		token, err := os.ReadFile(c.APITokenFile)
		if err != nil {
			logger.Error("unable to load GitHub API token from file", "err", err)
			return nil, fmt.Errorf("reading GitHub token from file: %w", err)
		}
		conf.GithubToken = strings.TrimSpace(string(token))
	}

	// The GitHub App transport mints installation tokens on demand and
	// refreshes them before they expire.
	ghExporter, err := exporter.NewExporter(&conf)
	if err != nil {
		logger.Error("unable to create GitHub client", "err", err)
		return nil, err
	}

	return integrations.NewCollectorIntegration(
		c.Name(),
		integrations.WithLogger(logger),
		integrations.WithCollectors(ghExporter),
	), nil
}
