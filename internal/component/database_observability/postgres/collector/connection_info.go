package collector

import (
	"context"
	"database/sql"
	"regexp"
	"strings"

	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/util/postgresdsn"
	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/atomic"
)

const ConnectionInfoName = "connection_info"

// EngineName is the value the postgres component uses to identify itself
// wherever an engine identifier is needed, e.g. the connection_info metric's
// "engine" label and the "engine" Loki label added to every log line.
const EngineName = "postgres"

var engineVersionRegex = regexp.MustCompile(`(?P<version>^[1-9]+\.[1-9]+)(?P<suffix>.*)?$`)

type ConnectionInfoArguments struct {
	DSN           string
	Registry      *prometheus.Registry
	EngineVersion string
	CloudProvider *database_observability.CloudProvider
	DB            *sql.DB
}

type ConnectionInfo struct {
	DSN           string
	Registry      *prometheus.Registry
	EngineVersion string
	InfoMetric    *prometheus.GaugeVec
	CloudProvider *database_observability.CloudProvider
	dbConnection  *sql.DB

	running *atomic.Bool
	stop    func()
}

func NewConnectionInfo(args ConnectionInfoArguments) (*ConnectionInfo, error) {
	infoMetric := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "database_observability",
		Name:      "connection_info",
		Help:      "Information about the connection",
	}, []string{"provider_name", "provider_region", "provider_account", "db_instance_identifier", "engine", "engine_version"})

	args.Registry.MustRegister(infoMetric)

	return &ConnectionInfo{
		DSN:           args.DSN,
		Registry:      args.Registry,
		EngineVersion: args.EngineVersion,
		InfoMetric:    infoMetric,
		CloudProvider: args.CloudProvider,
		dbConnection:  args.DB,
		running:       &atomic.Bool{},
	}, nil
}

func (c *ConnectionInfo) Name() string {
	return ConnectionInfoName
}

func (c *ConnectionInfo) Start(ctx context.Context) error {
	var (
		providerName         = "unknown"
		providerRegion       = "unknown"
		providerAccount      = "unknown"
		dbInstanceIdentifier = "unknown"
		engine               = EngineName
		engineVersion        = "unknown"
	)

	if c.CloudProvider != nil {
		if c.CloudProvider.AWS != nil {
			providerName = "aws"
			providerAccount = c.CloudProvider.AWS.ARN.AccountID
			providerRegion = c.CloudProvider.AWS.ARN.Region

			// We only support RDS database for now. Resource types and ARN formats are documented at: https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazonrds.html#amazonrds-resources-for-iam-policies
			if resource := c.CloudProvider.AWS.ARN.Resource; strings.HasPrefix(resource, "db:") {
				dbInstanceIdentifier = strings.TrimPrefix(resource, "db:")
			}
		}
		if c.CloudProvider.Azure != nil {
			providerName = "azure"
			dbInstanceIdentifier = c.CloudProvider.Azure.ServerName
			providerRegion = c.CloudProvider.Azure.ResourceGroup
			providerAccount = c.CloudProvider.Azure.SubscriptionID
		}
		if c.CloudProvider.GCP != nil {
			providerName = "gcp"
			providerRegion = c.CloudProvider.GCP.Region
			providerAccount = c.CloudProvider.GCP.ProjectID
			dbInstanceIdentifier = c.CloudProvider.GCP.InstanceID
		}
	} else {
		parts, err := postgresdsn.Parse(c.DSN)
		if err != nil {
			return err
		}
		if host, ok := parts["host"]; ok {
			if strings.HasSuffix(host, "rds.amazonaws.com") {
				providerName = "aws"
				matches := database_observability.RdsRegex.FindStringSubmatch(host)
				if len(matches) > 3 {
					dbInstanceIdentifier = matches[1]
					providerRegion = matches[3]
				}
			} else if strings.HasSuffix(host, "postgres.database.azure.com") {
				providerName = "azure"
				matches := database_observability.AzurePostgreSQLRegex.FindStringSubmatch(host)
				if len(matches) > 1 {
					dbInstanceIdentifier = matches[1]
				}
			}
		}
	}

	matches := engineVersionRegex.FindStringSubmatch(c.EngineVersion)
	if len(matches) > 1 {
		engineVersion = matches[1]
	}

	c.running.Store(true)

	labelValues := []string{providerName, providerRegion, providerAccount, dbInstanceIdentifier, engine, engineVersion}
	c.InfoMetric.WithLabelValues(labelValues...).Set(1)

	if c.dbConnection != nil {
		c.stop = database_observability.RunConnectionInfoMonitor(
			ctx,
			c.dbConnection,
			c.Registry,
			c.InfoMetric,
			labelValues,
			func() { c.running.Store(false) },
			nil,
		)
	}

	return nil
}

func (c *ConnectionInfo) Stopped() bool {
	return !c.running.Load()
}

func (c *ConnectionInfo) Stop() {
	if c.stop != nil {
		c.stop()
	}
	c.Registry.Unregister(c.InfoMetric)
	c.running.Store(false)
}
