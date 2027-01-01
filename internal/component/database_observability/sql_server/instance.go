package sql_server

import (
	"database/sql"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/component/discovery"
	http_service "github.com/grafana/alloy/internal/service/http"
	"github.com/grafana/alloy/syntax/alloytypes"
)

// databaseConfig is the normalized configuration of one monitored SQL Server
// instance, derived either from the component's top-level arguments
// (single-DSN form) or from one `database_instance` block.
type databaseConfig struct {
	name          string // empty in the top-level single-DSN form
	dsn           alloytypes.Secret
	cloudProvider *CloudProvider
	// targets holds the external exporter targets of the top-level single-DSN
	// form. It's always empty for `database_instance` blocks.
	targets []discovery.Target
	// rules holds the relabel rules applied to this instance's metrics and
	// logs. It's always empty in the top-level single-DSN form, which monitors
	// a single instance and so can be relabeled downstream instead.
	rules []*relabel.Config
}

// databaseConfigs returns one databaseConfig per monitored instance. When no
// `database_instance` blocks are defined, the top-level arguments describe a
// single unnamed instance.
func (a Arguments) databaseConfigs() []databaseConfig {
	if len(a.Databases) == 0 {
		return []databaseConfig{{
			dsn:           a.DataSourceName,
			cloudProvider: a.CloudProvider,
			targets:       a.Targets,
		}}
	}

	cfgs := make([]databaseConfig, 0, len(a.Databases))
	for _, db := range a.Databases {
		cfgs = append(cfgs, databaseConfig{
			name:          db.Name,
			dsn:           db.DataSourceName,
			cloudProvider: db.CloudProvider,
			rules:         db.Rules,
		})
	}
	return cfgs
}

// dbInstance holds the per-instance state of the component: the identity,
// connection, collectors, and metrics registry of a single monitored SQL
// Server instance.
type dbInstance struct {
	cfg         databaseConfig
	instanceKey string
	// serverKey identifies the server the instance connects to. It owns the
	// instance in a cluster, while instanceKey labels its metrics and logs.
	serverKey    string
	baseTarget   discovery.Target
	registry     *prometheus.Registry
	collectors   []Collector
	dbConnection *sql.DB
	healthErr    *atomic.String

	// exportedTargets holds the relabeled targets of this instance. It's set
	// once a connection is established and server info is known (before
	// collectors start), since the relabeling rules need the server_id. An
	// instance whose collectors failed to start still exports its targets.
	exportedTargets []discovery.Target
}

func newDBInstance(opts component.Options, cfg databaseConfig) (*dbInstance, error) {
	key, err := instanceKey(string(cfg.dsn))
	if err != nil {
		return nil, err
	}
	server, err := serverKey(string(cfg.dsn))
	if err != nil {
		return nil, err
	}

	baseTarget, err := getBaseTarget(opts, key, cfg.name)
	if err != nil {
		return nil, err
	}

	return &dbInstance{
		cfg:         cfg,
		instanceKey: key,
		serverKey:   server,
		baseTarget:  baseTarget,
		registry:    prometheus.NewRegistry(),
		healthErr:   atomic.NewString(""),
	}, nil
}

// metricsPath returns the HTTP path of an instance's metrics endpoint,
// relative to the component's root HTTP path. The unnamed instance of the
// top-level single-DSN form keeps the historical /metrics path.
func metricsPath(name string) string {
	if name == "" {
		return "/metrics"
	}
	return "/db/" + name + "/metrics"
}

// getBaseTarget returns the scrape target of the component's own metrics
// endpoint for a database instance.
func getBaseTarget(opts component.Options, instanceKey, name string) (discovery.Target, error) {
	data, err := opts.GetServiceData(http_service.ServiceName)
	if err != nil {
		return discovery.EmptyTarget, fmt.Errorf("failed to get HTTP information: %w", err)
	}
	httpData := data.(http_service.Data)

	return discovery.NewTargetFromMap(map[string]string{
		model.AddressLabel:     httpData.MemoryListenAddr,
		model.SchemeLabel:      "http",
		model.MetricsPathLabel: path.Join(httpData.HTTPPathForComponent(opts.ID), metricsPath(name)),
		"instance":             instanceKey,
		"job":                  database_observability.JobName,
	}), nil
}

// instanceKey returns a connection-string-derived identifier for the SQL Server
// instance, in the form "host:port/database". This mirrors what mysql/postgres
// components use to label metrics and logs.
//
// A named instance is identified as "host\instance/database" instead: several
// named instances can share a host, and their ports are assigned dynamically
// and resolved through the SQL Server Browser service, so the port is not part
// of their identity. An explicitly configured port is still included, as
// "host\instance:port/database".
func instanceKey(dsn string) (string, error) {
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		return "", err
	}
	return serverAddress(cfg) + "/" + cfg.Database, nil
}

// serverKey returns the identity of the server a DSN connects to, in the form
// "host:port" or "host\instance", lowercased because SQL Server host, instance
// and database names compare case-insensitively. It's used to reject
// database_instance blocks that point at the same server and as the
// clustering key, so that one node collects from a server.
//
// When a DSN sets both a named instance and a port, the driver connects to the
// port and ignores the instance name, so the key is "host:port" and doesn't
// carry the instance name.
//
// Azure SQL Database is the exception: each database on a logical server is a
// separate database engine that a connection can't leave with USE, so its key
// also carries the database, as "host:port/database".
func serverKey(dsn string) (string, error) {
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		return "", err
	}
	if cfg.Port != 0 {
		cfg.Instance = ""
	}
	key := serverAddress(cfg)
	if isAzureSQLDatabaseHost(cfg.Host) {
		key += "/" + cfg.Database
	}
	return strings.ToLower(key), nil
}

// serverAddress returns the host, port and named instance part of instanceKey.
func serverAddress(cfg msdsn.Config) string {
	host := cfg.Host
	if host == "" {
		host = "localhost"
	}

	switch {
	case cfg.Instance == "":
		port := cfg.Port
		if port == 0 {
			port = 1433
		}
		return fmt.Sprintf("%s:%d", host, port)
	case cfg.Port == 0:
		return host + `\` + cfg.Instance
	default:
		return fmt.Sprintf(`%s\%s:%d`, host, cfg.Instance, cfg.Port)
	}
}

// azureSQLDatabaseHostRegex matches the host names of Azure SQL Database
// logical servers, through their public or private endpoint, in the public,
// US Government and China clouds. Azure SQL Managed Instance host names have
// a DNS zone label before the domain (<mi>.<zone>.database.windows.net and
// <mi>.public.<zone>.database.windows.net), so they don't match.
var azureSQLDatabaseHostRegex = regexp.MustCompile(`^[a-z0-9-]+(\.privatelink)?\.database\.(windows\.net|usgovcloudapi\.net|chinacloudapi\.cn)$`)

// isAzureSQLDatabaseHost reports whether host is the name of an Azure SQL
// Database logical server. A custom DNS name or an IP address that resolves to
// a logical server isn't recognized.
func isAzureSQLDatabaseHost(host string) bool {
	return azureSQLDatabaseHostRegex.MatchString(strings.TrimSuffix(strings.ToLower(host), "."))
}
