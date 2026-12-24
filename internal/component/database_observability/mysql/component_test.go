package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/grafana/alloy/internal/static/integrations/mysqld_exporter"
	"github.com/grafana/ckit/peer"
	"github.com/grafana/ckit/shard"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	cmp "github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/component/database_observability/mysql/collector"
	"github.com/grafana/alloy/internal/component/discovery"
	exporter_mysql "github.com/grafana/alloy/internal/component/prometheus/exporter/mysql"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/service/cluster"
	http_service "github.com/grafana/alloy/internal/service/http"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
	"github.com/grafana/loki/pkg/push"
)

// testGetServiceData stubs the services the component requests: HTTP service
// data and a single-node mock cluster.
func testGetServiceData(name string) (any, error) {
	switch name {
	case cluster.ServiceName:
		return cluster.Mock(), nil
	default:
		return http_service.Data{MemoryListenAddr: "127.0.0.1:0", BaseHTTPPath: "/component"}, nil
	}
}

func Test_defaultExclusions(t *testing.T) {
	exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
	`

	var args Arguments
	err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
	require.NoError(t, err)

	assert.Equal(t, []string{
		"alloydbadmin",
		"alloydbmetadata",
		"azure_maintenance",
		"azure_sys",
		"cloudsqladmin",
		"rdsadmin",
	}, args.ExcludeSchemas)
}

func Test_disableQueryRedaction(t *testing.T) {
	t.Run("enable sql text when provided", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		query_samples {
			disable_query_redaction = true
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		assert.True(t, args.QuerySamplesArguments.DisableQueryRedaction)
	})

	t.Run("disable sql text when not provided (default behavior)", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		assert.False(t, args.QuerySamplesArguments.DisableQueryRedaction)
	})

	t.Run("setup consumers scrape interval is correctly parsed from config", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		setup_consumers {
			collect_interval = "1h"
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		assert.Equal(t, time.Hour, args.SetupConsumersArguments.CollectInterval)
	})
}

func TestQuerySamples_EnablePreClassifiedWaitEvents_ConfigParsing(t *testing.T) {
	t.Run("enabled by default", func(t *testing.T) {
		cfg := `
		data_source_name = ""
		forward_to = []
		targets = []
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		assert.True(t, args.QuerySamplesArguments.EnablePreClassifiedWaitEvents)
	})

	t.Run("explicitly false", func(t *testing.T) {
		cfg := `
		data_source_name = ""
		forward_to = []
		targets = []
		query_samples {
			enable_pre_classified_wait_events = false
		}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		assert.False(t, args.QuerySamplesArguments.EnablePreClassifiedWaitEvents)
	})
}

func TestQuerySamplesMaxSampleDefaults(t *testing.T) {
	var args Arguments
	args.SetToDefault()

	assert.Equal(t, 5, args.QuerySamplesArguments.MaxSamplesPerQuery)
	assert.Equal(t, 50, args.QuerySamplesArguments.MaxSamplesPerCollect)
}

func TestValidateQuerySamplesMaxSamples(t *testing.T) {
	base := func() Arguments {
		var args Arguments
		args.SetToDefault()
		args.DataSourceName = alloytypes.Secret("user:pass@tcp(localhost:3306)/app")
		return args
	}

	t.Run("negative max_samples_per_query is rejected", func(t *testing.T) {
		args := base()
		args.QuerySamplesArguments.MaxSamplesPerQuery = -1
		require.ErrorContains(t, args.Validate(), "query_samples.max_samples_per_query")
	})

	t.Run("negative max_samples_per_collect is rejected", func(t *testing.T) {
		args := base()
		args.QuerySamplesArguments.MaxSamplesPerCollect = -1
		require.ErrorContains(t, args.Validate(), "query_samples.max_samples_per_collect")
	})

	t.Run("invalid caps are ignored when query_samples is disabled", func(t *testing.T) {
		args := base()
		args.DisableCollectors = []string{collector.QuerySamplesCollector}
		args.QuerySamplesArguments.MaxSamplesPerQuery = -1
		args.QuerySamplesArguments.MaxSamplesPerCollect = -1
		require.NoError(t, args.Validate())
	})
}

func TestQuerySamplesMaxSamplesConfigParsing(t *testing.T) {
	cfg := `
		data_source_name = "user:pass@tcp(localhost:3306)/app"
		forward_to = []
		query_samples {
			max_samples_per_query   = 12
			max_samples_per_collect = 80
		}
	`

	var args Arguments
	require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
	assert.Equal(t, 12, args.QuerySamplesArguments.MaxSamplesPerQuery)
	assert.Equal(t, 80, args.QuerySamplesArguments.MaxSamplesPerCollect)
}

func Test_parseCloudProvider(t *testing.T) {
	t.Run("parse cloud provider block", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		cloud_provider {
			aws {
				arn = "arn:aws:rds:some-region:some-account:db:some-db-instance"
			}
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		assert.Equal(t, "arn:aws:rds:some-region:some-account:db:some-db-instance", args.CloudProvider.AWS.ARN)
	})

	t.Run("parse azure cloud provider block with all fields", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		cloud_provider {
			azure {
				subscription_id = "sub-12345-abcde"
				resource_group  = "my-resource-group"
				server_name     = "my-mysql-server"
			}
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		require.NotNil(t, args.CloudProvider)
		require.NotNil(t, args.CloudProvider.Azure)
		assert.Equal(t, "sub-12345-abcde", args.CloudProvider.Azure.SubscriptionID)
		assert.Equal(t, "my-resource-group", args.CloudProvider.Azure.ResourceGroup)
		assert.Equal(t, "my-mysql-server", args.CloudProvider.Azure.ServerName)
	})

	t.Run("parse azure cloud provider block without optional server_name", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		cloud_provider {
			azure {
				subscription_id = "sub-12345-abcde"
				resource_group  = "my-resource-group"
			}
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		require.NotNil(t, args.CloudProvider)
		require.NotNil(t, args.CloudProvider.Azure)
		assert.Equal(t, "sub-12345-abcde", args.CloudProvider.Azure.SubscriptionID)
		assert.Equal(t, "my-resource-group", args.CloudProvider.Azure.ResourceGroup)
		assert.Empty(t, args.CloudProvider.Azure.ServerName)
	})

	t.Run("parse gcp cloud provider block", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		cloud_provider {
			gcp {
				connection_name = "my-gcp-project:us-central1:my-cloud-sql-instance"
			}
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		require.NotNil(t, args.CloudProvider)
		require.NotNil(t, args.CloudProvider.GCP)
		assert.Equal(t, "my-gcp-project:us-central1:my-cloud-sql-instance", args.CloudProvider.GCP.ConnectionName)
	})

	t.Run("empty cloud provider block", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		assert.Nil(t, args.CloudProvider)
	})

	t.Run("multiple cloud providers returns error", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		cloud_provider {
			aws {
				arn = "arn:aws:rds:us-east-1:123456789012:db:mydb"
			}
			azure {
				subscription_id = "sub-12345-abcde"
				resource_group  = "my-resource-group"
			}
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.EqualError(t, err, "cloud_provider: at most one of aws, azure, or gcp must be specified")
	})
}

func Test_enableOrDisableCollectors(t *testing.T) {
	t.Run("nothing specified (default behavior)", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:   true,
			collector.SchemaDetailsCollector:  true,
			collector.QuerySamplesCollector:   true,
			collector.SetupConsumersCollector: true,
			collector.SetupActorsCollector:    true,
			collector.ExplainPlansCollector:   true,
			collector.LocksCollector:          false,
		}, actualCollectors)
	})

	t.Run("enable collectors", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		enable_collectors = ["query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:   true,
			collector.SchemaDetailsCollector:  true,
			collector.QuerySamplesCollector:   true,
			collector.SetupConsumersCollector: true,
			collector.SetupActorsCollector:    true,
			collector.ExplainPlansCollector:   true,
			collector.LocksCollector:          true,
		}, actualCollectors)
	})

	t.Run("disable collectors", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		disable_collectors = ["query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:   false,
			collector.SchemaDetailsCollector:  false,
			collector.QuerySamplesCollector:   false,
			collector.SetupConsumersCollector: false,
			collector.SetupActorsCollector:    false,
			collector.ExplainPlansCollector:   false,
			collector.LocksCollector:          false,
		}, actualCollectors)
	})

	t.Run("enable collectors takes precedence over disable collectors", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		disable_collectors = ["query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"]
		enable_collectors = ["query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:   true,
			collector.SchemaDetailsCollector:  true,
			collector.QuerySamplesCollector:   true,
			collector.SetupConsumersCollector: true,
			collector.SetupActorsCollector:    true,
			collector.ExplainPlansCollector:   true,
			collector.LocksCollector:          true,
		}, actualCollectors)
	})

	t.Run("enabling one and disabling others", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		disable_collectors = ["schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"]
		enable_collectors = ["query_details"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:   true,
			collector.SchemaDetailsCollector:  false,
			collector.QuerySamplesCollector:   false,
			collector.SetupConsumersCollector: false,
			collector.SetupActorsCollector:    false,
			collector.ExplainPlansCollector:   false,
			collector.LocksCollector:          false,
		}, actualCollectors)
	})

	t.Run("unknown collectors are ignored", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = ""
		forward_to = []
		targets = []
		enable_collectors = ["some_string"]
		disable_collectors = ["another_string"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:   true,
			collector.SchemaDetailsCollector:  true,
			collector.QuerySamplesCollector:   true,
			collector.SetupConsumersCollector: true,
			collector.SetupActorsCollector:    true,
			collector.ExplainPlansCollector:   true,
			collector.LocksCollector:          false,
		}, actualCollectors)
	})
}

func Test_addLokiLabels(t *testing.T) {
	t.Run("add required labels to loki entries", func(t *testing.T) {
		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()
		entryHandler := addLokiLabels(lokiClient, "some-instance-key", "some-server-id-hash", nil)

		go func() {
			ts := time.Now().UnixNano()
			entryHandler.Chan() <- loki.Entry{
				Entry: push.Entry{
					Timestamp: time.Unix(0, ts),
					Line:      "some-message",
				},
			}
		}()

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		require.Len(t, lokiClient.Received(), 1)
		assert.Equal(t, model.LabelSet{
			"job":       database_observability.JobName,
			"instance":  model.LabelValue("some-instance-key"),
			"server_id": model.LabelValue("some-server-id-hash"),
			"engine":    model.LabelValue(collector.EngineName),
		}, lokiClient.Received()[0].Labels)
		assert.Equal(t, "some-message", lokiClient.Received()[0].Line)
	})

	t.Run("per-database rules run after the required labels", func(t *testing.T) {
		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		staticRule := relabel.DefaultRelabelConfig
		staticRule.TargetLabel = "environment"
		staticRule.Replacement = "production"

		// Derives a label from server_id, which addLokiLabels sets, to prove
		// the rules see the component's own labels.
		var shortIDRegex relabel.Regexp
		require.NoError(t, shortIDRegex.UnmarshalText([]byte("(.{4}).*")))

		derivedRule := relabel.DefaultRelabelConfig
		derivedRule.SourceLabels = []string{"server_id"}
		derivedRule.Regex = shortIDRegex
		derivedRule.TargetLabel = "short_id"
		derivedRule.Replacement = "$1"

		entryHandler := addLokiLabels(lokiClient, "some-instance-key", "abcdefgh", []*relabel.Config{&staticRule, &derivedRule})

		go func() {
			entryHandler.Chan() <- loki.Entry{
				Entry: push.Entry{
					Timestamp: time.Now(),
					Line:      "some-message",
				},
			}
		}()

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		assert.Equal(t, model.LabelSet{
			"job":         database_observability.JobName,
			"instance":    model.LabelValue("some-instance-key"),
			"server_id":   model.LabelValue("abcdefgh"),
			"engine":      model.LabelValue(collector.EngineName),
			"environment": model.LabelValue("production"),
			"short_id":    model.LabelValue("abcd"),
		}, lokiClient.Received()[0].Labels)
	})
}

// TestMySQL_Update_DBUnavailable_ReportsUnhealthy tests that the component does not return an error when the database is unavailable,
// but reports unhealthy with the error message from the database.
func TestMySQL_Update_DBUnavailable_ReportsUnhealthy(t *testing.T) {
	args := Arguments{DataSourceName: "user:pass@tcp(127.0.0.1:1)/db"}
	opts := cmp.Options{
		ID:             "test.mysql",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) {},
	}
	c, err := New(opts, args)
	require.NoError(t, err)
	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeUnhealthy, h.Health)
	assert.NotEmpty(t, h.Message)
}

// TestMySQL_StartCollectors_ReportsUnhealthy_StackedErrors tests that the component tries to start collectors on a best effort basis,
// reports unhealthy stacking errors for the collectors that failed to start and generate metrics for the collectors that started successfully.
func TestMySQL_StartCollectors_ReportsUnhealthy_StackedErrors(t *testing.T) {
	args := Arguments{
		DataSourceName:    "user:pass@tcp(127.0.0.1:3306)/db",
		DisableCollectors: []string{"query_details", "schema_details", "setup_consumers", "setup_actors", "explain_plans"},
		EnableCollectors:  []string{"query_samples", "locks"},
		QuerySamplesArguments: QuerySamplesArguments{
			CollectInterval:       time.Second,
			DisableQueryRedaction: true,
		},
		LocksArguments: LocksArguments{
			CollectInterval: time.Second,
			Threshold:       time.Second,
		},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}
	var gotExports cmp.Exports
	opts := cmp.Options{
		ID:             "test.mysql",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) { gotExports = e },
	}

	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	defer db.Close()

	// First ping to the database succeeds, so we can start collectors
	mock.ExpectPing()
	// Engine info succeeds (if reached)
	mock.ExpectQuery(`SELECT @@server_uuid, @@hostname, VERSION\(\)`).WillReturnRows(sqlmock.NewRows([]string{"server_uuid", "hostname", "version"}).AddRow("uuid-1", "test-hostname", "8.0.0"))
	// QuerySample constructor queries uptime and fails
	mock.ExpectQuery(regexp.QuoteMeta("SELECT variable_value FROM performance_schema.global_status WHERE variable_name = 'UPTIME'")).
		WillReturnRows(sqlmock.NewRows([]string{"variable_value"}).AddRow(1))
	// Locks constructor Ping fails
	mock.ExpectPing().WillReturnError(assert.AnError)
	// Locks constructor Ping succeeds
	mock.ExpectPing()

	c, err := new(opts, args, func(_ string, _ string) (*sql.DB, error) { return db, nil })
	require.NoError(t, err)

	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeUnhealthy, h.Health)
	assert.Contains(t, h.Message, collector.LocksCollector)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.NotEmpty(t, exported.Targets)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/metrics", nil)
	c.Handler().ServeHTTP(rec, req)
	body := rec.Body.String()
	// connection_info remains 1 with labels
	assert.Regexp(t, `(?m)^database_observability_connection_info\{[^}]*engine=\"mysql\"[^}]*engine_version=\"8\.0\.0\"[^}]*\}\s+1(\.0+)?$`, body)
}

func TestMySQL_Reconnection(t *testing.T) {
	t.Run("tryReconnect fails and maintains health error", func(t *testing.T) {
		opts := cmp.Options{
			ID:             "test",
			Logger:         logging.NewSlogNop(),
			OnStateChange:  func(e cmp.Exports) {},
			GetServiceData: testGetServiceData,
		}

		args := Arguments{
			DataSourceName: alloytypes.Secret("user:pass@tcp(127.0.0.1:1)/db?timeout=100ms"),
			ForwardTo:      []loki.LogsReceiver{},
			Targets:        []discovery.Target{},
		}

		c, err := New(opts, args)
		require.NoError(t, err)

		c.loadInstances()[0].healthErr.Store("initial error")

		err = c.tryReconnect(context.Background())
		assert.Error(t, err)
		assert.NotEmpty(t, c.loadInstances()[0].healthErr.Load())
	})

	t.Run("tryReconnect succeeds and clears health error", func(t *testing.T) {
		opts := cmp.Options{
			ID:             "test",
			Logger:         logging.NewSlogNop(),
			OnStateChange:  func(e cmp.Exports) {},
			GetServiceData: testGetServiceData,
		}

		args := Arguments{
			DataSourceName:    alloytypes.Secret("user:pass@tcp(127.0.0.1:3306)/db"),
			ForwardTo:         []loki.LogsReceiver{},
			Targets:           []discovery.Target{},
			DisableCollectors: []string{"query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"},
			HealthCheckArguments: HealthCheckArguments{
				CollectInterval: 1 * time.Hour,
			},
		}

		// First mock: will fail
		db1, mock1, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
		require.NoError(t, err)
		defer db1.Close()

		mock1.ExpectPing().WillReturnError(assert.AnError)

		c := &Component{
			opts:    opts,
			args:    args,
			fanout:  loki.NewFanout(args.ForwardTo),
			handler: loki.NewLogsReceiver(),
			openSQL: func(_ string, _ string) (*sql.DB, error) { return db1, nil },
		}
		c.storeInstances([]*dbInstance{{
			cfg:         databaseConfig{dsn: args.DataSourceName},
			instanceKey: "test-instance",
			baseTarget: discovery.NewTargetFromMap(map[string]string{
				"instance": "test-instance",
				"job":      "database_observability",
			}),
			registry:  prometheus.NewRegistry(),
			healthErr: atomic.NewString(""),
		}})

		// First attempt: connection fails
		err = c.tryReconnect(context.Background())
		assert.Error(t, err)
		assert.NotEmpty(t, c.loadInstances()[0].healthErr.Load())

		// Second mock: will succeed
		db2, mock2, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
		require.NoError(t, err)
		defer db2.Close()

		mock2.ExpectPing()
		mock2.ExpectQuery(`SELECT @@server_uuid, @@hostname, VERSION\(\)`).
			WillReturnRows(sqlmock.NewRows([]string{"server_uuid", "hostname", "version"}).
				AddRow("uuid-1", "host-1", "8.0.0"))
		mock2.ExpectPing()

		c.openSQL = func(_ string, _ string) (*sql.DB, error) { return db2, nil }

		// Second attempt: connection succeeds and clears error
		err = c.tryReconnect(context.Background())
		assert.NoError(t, err)
		assert.Empty(t, c.loadInstances()[0].healthErr.Load())
	})

	t.Run("Run exits on context cancellation", func(t *testing.T) {
		opts := cmp.Options{
			ID:             "test",
			Logger:         logging.NewSlogNop(),
			OnStateChange:  func(e cmp.Exports) {},
			GetServiceData: testGetServiceData,
		}

		args := Arguments{
			DataSourceName: alloytypes.Secret("user:pass@tcp(127.0.0.1:1)/db?timeout=100ms"),
			ForwardTo:      []loki.LogsReceiver{},
			Targets:        []discovery.Target{},
		}

		c, err := New(opts, args)
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())

		runErr := make(chan error, 1)
		go func() {
			runErr <- c.Run(ctx)
		}()

		time.Sleep(100 * time.Millisecond)
		cancel()

		select {
		case err := <-runErr:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not exit after context cancellation")
		}
	})
}

func Test_PrometheusExporterBlock(t *testing.T) {
	t.Run("absent when not specified", func(t *testing.T) {
		cfg := `
			data_source_name = ""
			forward_to = []
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)
		assert.Nil(t, args.PrometheusExporter)
	})

	t.Run("present with defaults when empty block", func(t *testing.T) {
		cfg := `
			data_source_name = ""
			forward_to = []
			prometheus_exporter {}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)
		require.NotNil(t, args.PrometheusExporter)
		exporterArgs := exporter_mysql.Arguments(*args.PrometheusExporter)
		assert.Equal(t, 2, exporterArgs.LockWaitTimeout) // default value
	})

	t.Run("present with custom collectors", func(t *testing.T) {
		cfg := `
			data_source_name = ""
			forward_to = []
			prometheus_exporter {
			  enable_collectors = ["perf_schema.eventsstatements", "perf_schema.eventswaits"]
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)
		require.NotNil(t, args.PrometheusExporter)
		exporterArgs := exporter_mysql.Arguments(*args.PrometheusExporter)
		assert.Equal(t, 2, exporterArgs.LockWaitTimeout) // default value
		assert.Equal(t, []string{"perf_schema.eventsstatements", "perf_schema.eventswaits"}, args.PrometheusExporter.EnableCollectors)
	})

	t.Run("error when both prometheus_exporter and targets are set", func(t *testing.T) {
		cfg := `
			data_source_name = ""
			forward_to = []
			targets = [{"__address__" = "localhost:9104"}]
			prometheus_exporter {}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, "prometheus_exporter and targets are mutually exclusive")
	})
}

func Test_databaseInstanceBlocks(t *testing.T) {
	t.Run("parse database blocks", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"
				cloud_provider {
					aws {
						arn = "arn:aws:rds:us-east-1:123456789012:db:orders"
					}
				}
			}
			database_instance "billing" {
				data_source_name = "user:pass@tcp(localhost:3306)/billing"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)

		require.Len(t, args.Databases, 2)
		assert.Equal(t, "orders", args.Databases[0].Name)
		assert.Equal(t, alloytypes.Secret("user:pass@tcp(localhost:3306)/orders"), args.Databases[0].DataSourceName)
		require.NotNil(t, args.Databases[0].CloudProvider)
		assert.Equal(t, "arn:aws:rds:us-east-1:123456789012:db:orders", args.Databases[0].CloudProvider.AWS.ARN)
		assert.Equal(t, "billing", args.Databases[1].Name)
	})

	t.Run("data_source_name and database_instance blocks are mutually exclusive", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, "data_source_name and database_instance blocks are mutually exclusive")
	})

	t.Run("targets and database_instance blocks are mutually exclusive", func(t *testing.T) {
		cfg := `
			forward_to = []
			targets = [{"__address__" = "localhost:9104"}]
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, "targets and database_instance blocks are mutually exclusive")
	})

	t.Run("cloud_provider and database_instance blocks are mutually exclusive", func(t *testing.T) {
		cfg := `
			forward_to = []
			cloud_provider {
				aws {
					arn = "arn:aws:rds:us-east-1:123456789012:db:mydb"
				}
			}
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, "cloud_provider and database_instance blocks are mutually exclusive")
	})

	t.Run("duplicate database_instance block labels", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"
			}
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/billing"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `duplicate database_instance block label "orders"`)
	})

	t.Run("invalid database block label", func(t *testing.T) {
		// The syntax parser rejects non-identifier labels itself; the Validate
		// check is a backstop for programmatically constructed Arguments.
		args := Arguments{
			Databases: []DatabaseArguments{
				{Name: "bad name", DataSourceName: "user:pass@tcp(localhost:3306)/orders"},
			},
		}
		err := args.Validate()
		require.ErrorContains(t, err, "must be a valid identifier")
	})

	t.Run("database blocks resolving to the same server", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"
			}
			database_instance "orders_replica" {
				data_source_name = "other:pass@tcp(localhost:3306)/orders"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, "resolve to the same server")
	})

	t.Run("targets is not a valid attribute of database_instance blocks", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"
				targets = [{"__address__" = "localhost:9104"}]
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `unrecognized attribute name "targets"`)
	})

	t.Run("parse relabel rules", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"

				rule {
					target_label = "environment"
					replacement  = "production"
				}
				rule {
					source_labels = ["server_id"]
					regex         = "(.{8}).*"
					target_label  = "short_id"
					replacement   = "$1"
				}
			}
			database_instance "billing" {
				data_source_name = "user:pass@tcp(localhost:3306)/billing"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)

		require.Len(t, args.Databases[0].Rules, 2)
		assert.Equal(t, "environment", args.Databases[0].Rules[0].TargetLabel)
		assert.Equal(t, "production", args.Databases[0].Rules[0].Replacement)
		// The defaults of a relabel rule are applied per block.
		assert.Equal(t, relabel.Replace, args.Databases[0].Rules[0].Action)
		assert.Equal(t, "(.*)", args.Databases[0].Rules[0].Regex.String())

		assert.Equal(t, []string{"server_id"}, args.Databases[0].Rules[1].SourceLabels)
		assert.Equal(t, "(.{8}).*", args.Databases[0].Rules[1].Regex.String())

		assert.Empty(t, args.Databases[1].Rules)

		// The rules reach the per-database config that drives both paths.
		cfgs := args.databaseConfigs()
		require.Len(t, cfgs, 2)
		assert.Len(t, cfgs[0].rules, 2)
		assert.Empty(t, cfgs[1].rules)
	})

	t.Run("a rule must not overwrite a reserved label", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"

				rule {
					target_label = "server_id"
					replacement  = "mine"
				}
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `database_instance "orders": rule 1: target_label "server_id" is reserved`)
	})

	t.Run("a rule must not use a filtering action", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"

				rule {
					action        = "drop"
					source_labels = ["op"]
					regex         = "query_sample"
				}
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `database_instance "orders": rule 1: action "drop" isn't supported`)
	})

	t.Run("two blocks must not rewrite instance to the same value", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"

				rule {
					target_label = "instance"
					replacement  = "shared_name"
				}
			}
			database_instance "billing" {
				data_source_name = "user:pass@tcp(localhost:3306)/billing"

				rule {
					target_label = "instance"
					replacement  = "shared_name"
				}
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `database_instance blocks "orders" and "billing" both set the instance label to "shared_name"`)
	})

	t.Run("distinct instance rewrites are allowed", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"

				rule {
					target_label = "instance"
					replacement  = "orders_db"
				}
			}
			database_instance "billing" {
				data_source_name = "user:pass@tcp(localhost:3306)/billing"

				rule {
					target_label = "instance"
					replacement  = "billing_db"
				}
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
	})

	t.Run("a rule that only removes its target label is rejected", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"

				rule {
					target_label = "environment"
				}
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `database_instance "orders": rule 1: replacement "$1" expands to an empty value, which removes target_label "environment"`)
	})

	t.Run("a labeldrop rule must not remove a reserved label", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "user:pass@tcp(localhost:3306)/orders"

				rule {
					action = "labeldrop"
					regex  = "server_.*"
				}
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `database_instance "orders": rule 1: labeldrop regex "server_.*" matches reserved label "server_id"`)
	})
}

func multiDatabaseTestMockDB(t *testing.T, uuid string) *sql.DB {
	t.Helper()

	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	mock.MatchExpectationsInOrder(false)
	mock.ExpectPing()
	mock.ExpectPing()
	mock.ExpectQuery(`SELECT @@server_uuid, @@hostname, VERSION\(\)`).
		WillReturnRows(sqlmock.NewRows([]string{"server_uuid", "hostname", "version"}).
			AddRow(uuid, "host-"+uuid, "8.0.0"))
	return db
}

func TestMySQL_MultipleDatabases(t *testing.T) {
	args := Arguments{
		Databases: []DatabaseArguments{
			{Name: "a", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db1"},
			{Name: "b", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db2"},
		},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}

	var gotExports cmp.Exports
	opts := cmp.Options{
		ID:             "test.mysql",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) { gotExports = e },
	}

	dbA := multiDatabaseTestMockDB(t, "uuid-a")
	dbB := multiDatabaseTestMockDB(t, "uuid-b")

	c, err := new(opts, args, func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "/db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeHealthy, h.Health)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 2)

	instanceA, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "tcp(127.0.0.1:3306)/db1", instanceA)
	pathA, _ := exported.Targets[0].Get(model.MetricsPathLabel)
	assert.True(t, strings.HasSuffix(pathA, "/db/a/metrics"), "unexpected metrics path %q", pathA)

	instanceB, _ := exported.Targets[1].Get("instance")
	assert.Equal(t, "tcp(127.0.0.1:3306)/db2", instanceB)
	pathB, _ := exported.Targets[1].Get(model.MetricsPathLabel)
	assert.True(t, strings.HasSuffix(pathB, "/db/b/metrics"), "unexpected metrics path %q", pathB)

	// Each database is served on its own metrics path.
	for _, path := range []string{"/db/a/metrics", "/db/b/metrics"} {
		rec := httptest.NewRecorder()
		c.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "database_observability_connection_info")
	}

	// The single-database /metrics path is not served when database_instance blocks are used.
	rec := httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// TestMySQL_PerDatabaseRules_Targets checks that the rules of a
// database_instance block are applied to that database's exported target only,
// and that they run after the component's own relabeling rules.
func TestMySQL_PerDatabaseRules_Targets(t *testing.T) {
	envRule := relabel.DefaultRelabelConfig
	envRule.TargetLabel = "environment"
	envRule.Replacement = "production"

	var shortIDRegex relabel.Regexp
	require.NoError(t, shortIDRegex.UnmarshalText([]byte("(.{8}).*")))

	// Derived from server_id, which GetRelabelingRules sets.
	shortIDRule := relabel.DefaultRelabelConfig
	shortIDRule.SourceLabels = []string{"server_id"}
	shortIDRule.Regex = shortIDRegex
	shortIDRule.TargetLabel = "short_id"
	shortIDRule.Replacement = "$1"

	stagingRule := relabel.DefaultRelabelConfig
	stagingRule.TargetLabel = "environment"
	stagingRule.Replacement = "staging"

	args := Arguments{
		Databases: []DatabaseArguments{
			{Name: "a", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db1", Rules: []*relabel.Config{&envRule, &shortIDRule}},
			{Name: "b", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db2", Rules: []*relabel.Config{&stagingRule}},
		},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}
	require.NoError(t, args.Validate())

	var gotExports cmp.Exports
	opts := cmp.Options{
		ID:             "test.mysql",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) { gotExports = e },
	}

	dbA := multiDatabaseTestMockDB(t, "uuid-a")
	dbB := multiDatabaseTestMockDB(t, "uuid-b")

	_, err := new(opts, args, func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "/db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 2)

	envA, _ := exported.Targets[0].Get("environment")
	assert.Equal(t, "production", envA)

	// short_id is derived from server_id, so it can only be set if the
	// per-database rules ran after the component's own.
	serverIDA, _ := exported.Targets[0].Get("server_id")
	require.Len(t, serverIDA, 64, "server_id should be a sha256 hex digest")
	shortIDA, _ := exported.Targets[0].Get("short_id")
	assert.Equal(t, serverIDA[:8], shortIDA)

	// The second database has its own rules, and not those of the first.
	envB, _ := exported.Targets[1].Get("environment")
	assert.Equal(t, "staging", envB)
	_, hasShortIDB := exported.Targets[1].Get("short_id")
	assert.False(t, hasShortIDB, "short_id should only be set on the database whose rule sets it")
}

func TestMySQL_MultipleDatabases_PartialFailure(t *testing.T) {
	args := Arguments{
		Databases: []DatabaseArguments{
			{Name: "a", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db1"},
			{Name: "b", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db2"},
		},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}

	var gotExports cmp.Exports
	opts := cmp.Options{
		ID:             "test.mysql",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) { gotExports = e },
	}

	dbA := multiDatabaseTestMockDB(t, "uuid-a")

	dbB, mockB, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	t.Cleanup(func() { dbB.Close() })
	mockB.ExpectPing().WillReturnError(assert.AnError)

	c, err := new(opts, args, func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "/db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeUnhealthy, h.Health)
	assert.Contains(t, h.Message, `database "b"`)

	// Only the connected database exports targets.
	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 1)
	instance, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "tcp(127.0.0.1:3306)/db1", instance)
}

// TestMySQL_Update_FailedRebuildKeepsOldInstances tests that when Update can't
// build the new instances, it returns an error and the previous instances keep
// running untouched.
func TestMySQL_Update_FailedRebuildKeepsOldInstances(t *testing.T) {
	failGetServiceData := false
	opts := cmp.Options{
		ID:     "test.mysql",
		Logger: logging.NewSlogNop(),
		GetServiceData: func(name string) (any, error) {
			if failGetServiceData {
				return nil, assert.AnError
			}
			return testGetServiceData(name)
		},
		OnStateChange: func(e cmp.Exports) {},
	}
	args := Arguments{
		DataSourceName:    "user:pass@tcp(127.0.0.1:3306)/db",
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}

	db := multiDatabaseTestMockDB(t, "uuid-1")

	c, err := new(opts, args, func(_ string, _ string) (*sql.DB, error) { return db, nil })
	require.NoError(t, err)

	before := c.loadInstances()
	require.Len(t, before, 1)
	require.NotEmpty(t, before[0].collectors)

	failGetServiceData = true
	err = c.Update(args)
	require.Error(t, err)

	after := c.loadInstances()
	require.Len(t, after, 1)
	assert.Same(t, before[0], after[0])
	assert.NotEmpty(t, after[0].collectors)
	assert.Equal(t, cmp.HealthTypeHealthy, c.CurrentHealth().Health)
}

// fakeCluster is a cluster.Cluster implementation with controllable
// readiness and per-key ownership.
type fakeCluster struct {
	ready    bool
	disabled bool
	owned    map[shard.Key]bool
	err      error
}

func (f *fakeCluster) Lookup(key shard.Key, _ int, _ shard.Op) ([]peer.Peer, error) {
	if f.err != nil {
		return nil, f.err
	}
	return []peer.Peer{{Name: "peer", Self: f.owned[key]}}, nil
}

func (f *fakeCluster) Peers() []peer.Peer { return nil }

func (f *fakeCluster) Ready() bool { return f.ready }

func (f *fakeCluster) Enabled() bool { return !f.disabled }

var (
	clusterKeyDB1 = shard.StringKey("tcp(127.0.0.1:3306)/db1")
	clusterKeyDB2 = shard.StringKey("tcp(127.0.0.1:3306)/db2")
)

func clusteringTestOptions(t *testing.T, fake *fakeCluster, gotExports *cmp.Exports) cmp.Options {
	t.Helper()

	return cmp.Options{
		ID:     "test.mysql",
		Logger: logging.NewSlogNop(),
		GetServiceData: func(name string) (any, error) {
			if name == cluster.ServiceName {
				return fake, nil
			}
			return testGetServiceData(name)
		},
		OnStateChange: func(e cmp.Exports) { *gotExports = e },
	}
}

func clusteringTestArgs() Arguments {
	return Arguments{
		Databases: []DatabaseArguments{
			{Name: "a", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db1"},
			{Name: "b", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db2"},
		},
		Clustering:        cluster.ComponentBlock{Enabled: true},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}
}

func TestMySQL_Clustering_DistributesDatabases(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := multiDatabaseTestMockDB(t, "uuid-a")
	var connected []string
	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		connected = append(connected, dsn)
		return dbA, nil
	})
	require.NoError(t, err)

	// Only the owned database runs and connects.
	instances := c.loadInstances()
	require.Len(t, instances, 1)
	assert.Equal(t, "tcp(127.0.0.1:3306)/db1", instances[0].instanceKey)
	require.Len(t, connected, 1)
	assert.Contains(t, connected[0], "/db1")

	// Only the owned database exports its target.
	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 1)
	instance, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "tcp(127.0.0.1:3306)/db1", instance)
}

func TestMySQL_Clustering_NotReadyOwnsNothing(t *testing.T) {
	// The hash owns both databases, so only the readiness gate can produce
	// zero instances: this pins the Ready() check specifically.
	fake := &fakeCluster{ready: false, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: true}}
	var gotExports cmp.Exports

	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, _ string) (*sql.DB, error) {
		t.Error("unexpected database connection while the cluster is not ready")
		return nil, assert.AnError
	})
	require.NoError(t, err)

	assert.Empty(t, c.loadInstances())

	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeHealthy, h.Health)
	assert.Contains(t, h.Message, "no databases are currently owned")

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	assert.Empty(t, exported.Targets)
}

func TestMySQL_Clustering_DisabledOwnsEverything(t *testing.T) {
	// The cluster owns nothing locally, but with the clustering block
	// disabled the component must ignore it entirely.
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{}}
	var gotExports cmp.Exports

	args := clusteringTestArgs()
	args.Clustering.Enabled = false

	dbA := multiDatabaseTestMockDB(t, "uuid-a")
	dbB := multiDatabaseTestMockDB(t, "uuid-b")
	c, err := new(clusteringTestOptions(t, fake, &gotExports), args, func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "/db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	assert.Len(t, c.loadInstances(), 2)
}

func TestMySQL_Clustering_ReconcileOnOwnershipChange(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := multiDatabaseTestMockDB(t, "uuid-a")
	dbB := multiDatabaseTestMockDB(t, "uuid-b")
	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "/db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	before := c.loadInstances()
	require.Len(t, before, 1)
	require.Equal(t, "tcp(127.0.0.1:3306)/db1", before[0].instanceKey)

	// Unchanged ownership: reconciling is a no-op that keeps the same instances.
	c.reconcileCluster()
	after := c.loadInstances()
	require.Len(t, after, 1)
	assert.Same(t, before[0], after[0])

	// Ownership moves to db2: the db1 instance stops and db2 starts.
	fake.owned = map[shard.Key]bool{clusterKeyDB1: false, clusterKeyDB2: true}
	c.reconcileCluster()

	after = c.loadInstances()
	require.Len(t, after, 1)
	assert.Equal(t, "tcp(127.0.0.1:3306)/db2", after[0].instanceKey)
	assert.Empty(t, before[0].collectors)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 1)
	instance, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "tcp(127.0.0.1:3306)/db2", instance)
}

func TestMySQL_Clustering_NotifyClusterChange(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := multiDatabaseTestMockDB(t, "uuid-a")
	dbB := multiDatabaseTestMockDB(t, "uuid-b")
	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "/db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_ = c.Run(ctx)
	}()

	// The channel send in NotifyClusterChange orders this write before the
	// reconcile goroutine's read of the fake cluster.
	fake.owned = map[shard.Key]bool{clusterKeyDB1: false, clusterKeyDB2: true}
	c.NotifyClusterChange()

	require.Eventually(t, func() bool {
		instances := c.loadInstances()
		return len(instances) == 1 && instances[0].instanceKey == "tcp(127.0.0.1:3306)/db2"
	}, 5*time.Second, 10*time.Millisecond)

	cancel()
	select {
	case <-runDone:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not exit after context cancellation")
	}
}

func TestMySQL_Clustering_SingleDatabaseStandby(t *testing.T) {
	// The single-DSN form participates in clustering too: a node that
	// doesn't own the database goes standby instead of collecting.
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{shard.StringKey("tcp(127.0.0.1:3306)/db"): false}}
	var gotExports cmp.Exports

	args := Arguments{
		DataSourceName:    "user:pass@tcp(127.0.0.1:3306)/db",
		Clustering:        cluster.ComponentBlock{Enabled: true},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}

	c, err := new(clusteringTestOptions(t, fake, &gotExports), args, func(_ string, _ string) (*sql.DB, error) {
		t.Error("unexpected database connection on a non-owning node")
		return nil, assert.AnError
	})
	require.NoError(t, err)

	assert.Empty(t, c.loadInstances())
	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeHealthy, h.Health)
	assert.Contains(t, h.Message, "no databases are currently owned")
}

func TestMySQL_Clustering_UpdateRecomputesOwnership(t *testing.T) {
	clusterKeyDB3 := shard.StringKey("tcp(127.0.0.1:3306)/db3")
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false, clusterKeyDB3: true}}
	var gotExports cmp.Exports

	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "/db3"):
			return multiDatabaseTestMockDB(t, "uuid-c"), nil
		default:
			return multiDatabaseTestMockDB(t, "uuid-a"), nil
		}
	})
	require.NoError(t, err)
	require.Len(t, c.loadInstances(), 1)

	// A config reload re-applies the ownership filter to the new database set.
	args := clusteringTestArgs()
	args.Databases = append(args.Databases, DatabaseArguments{Name: "c", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db3"})
	require.NoError(t, c.Update(args))

	instances := c.loadInstances()
	require.Len(t, instances, 2)
	assert.ElementsMatch(t,
		[]string{"tcp(127.0.0.1:3306)/db1", "tcp(127.0.0.1:3306)/db3"},
		[]string{instances[0].instanceKey, instances[1].instanceKey})
}

func TestMySQL_Clustering_LookupErrorOwnsNothing(t *testing.T) {
	// A lookup only errors while no peer is eligible to own a key, as on a
	// node that hasn't joined as a participant yet. Failing open there would
	// make every node of a freshly started cluster connect to every database.
	fake := &fakeCluster{ready: true, err: assert.AnError}
	var gotExports cmp.Exports

	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, _ string) (*sql.DB, error) {
		t.Error("unexpected database connection while no peer is eligible to own databases")
		return nil, assert.AnError
	})
	require.NoError(t, err)

	assert.Empty(t, c.loadInstances())

	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeHealthy, h.Health)
	assert.Contains(t, h.Message, "no databases are currently owned")

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	assert.Empty(t, exported.Targets)
}

func TestMySQL_Clustering_ReconcilePicksUpDatabasesAfterLookupError(t *testing.T) {
	fake := &fakeCluster{ready: true, err: assert.AnError}
	var gotExports cmp.Exports

	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "/db1"):
			return multiDatabaseTestMockDB(t, "uuid-a"), nil
		default:
			return multiDatabaseTestMockDB(t, "uuid-b"), nil
		}
	})
	require.NoError(t, err)
	require.Empty(t, c.loadInstances())

	// The node becomes a participant: lookups succeed and it owns db1.
	fake.err = nil
	fake.owned = map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}
	c.reconcileCluster()

	instances := c.loadInstances()
	require.Len(t, instances, 1)
	assert.Equal(t, "tcp(127.0.0.1:3306)/db1", instances[0].instanceKey)
	assert.NotEmpty(t, instances[0].collectors)
}

func TestMySQL_Clustering_ClusterServiceDisabledOwnsEverything(t *testing.T) {
	// With the cluster service disabled, the component's clustering block must
	// be ignored. Lookups error until the node has joined as a participant after
	// its initial load, and that must not leave every database unowned.
	fake := &fakeCluster{ready: true, disabled: true, err: assert.AnError}
	var gotExports cmp.Exports

	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "/db1"):
			return multiDatabaseTestMockDB(t, "uuid-a"), nil
		default:
			return multiDatabaseTestMockDB(t, "uuid-b"), nil
		}
	})
	require.NoError(t, err)

	assert.Len(t, c.loadInstances(), 2)
}

func TestMySQL_Clustering_ReconcileMovesOnlyChangedDatabases(t *testing.T) {
	clusterKeyDB3 := shard.StringKey("tcp(127.0.0.1:3306)/db3")
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: true, clusterKeyDB3: false}}
	var gotExports cmp.Exports

	args := clusteringTestArgs()
	args.Databases = append(args.Databases, DatabaseArguments{Name: "c", DataSourceName: "user:pass@tcp(127.0.0.1:3306)/db3"})

	c, err := new(clusteringTestOptions(t, fake, &gotExports), args, func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "/db1"):
			return multiDatabaseTestMockDB(t, "uuid-a"), nil
		case strings.Contains(dsn, "/db2"):
			return multiDatabaseTestMockDB(t, "uuid-b"), nil
		default:
			return multiDatabaseTestMockDB(t, "uuid-c"), nil
		}
	})
	require.NoError(t, err)

	before := c.loadInstances()
	require.Len(t, before, 2)
	instA, instB := before[0], before[1]
	require.Equal(t, "tcp(127.0.0.1:3306)/db1", instA.instanceKey)
	require.Equal(t, "tcp(127.0.0.1:3306)/db2", instB.instanceKey)

	// db2 moves away and db3 moves in: db1 must keep running untouched.
	fake.owned = map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false, clusterKeyDB3: true}
	c.reconcileCluster()

	after := c.loadInstances()
	require.Len(t, after, 2)
	assert.Same(t, instA, after[0])
	assert.NotEmpty(t, instA.collectors)
	assert.Equal(t, "tcp(127.0.0.1:3306)/db3", after[1].instanceKey)
	assert.NotEmpty(t, after[1].collectors)
	assert.Empty(t, instB.collectors)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 2)
	first, _ := exported.Targets[0].Get("instance")
	second, _ := exported.Targets[1].Get("instance")
	assert.Equal(t, []string{"tcp(127.0.0.1:3306)/db1", "tcp(127.0.0.1:3306)/db3"}, []string{first, second})
}

func Test_resolveExporterArgs(t *testing.T) {
	// The collectors whose metrics Database Observability reads.
	wantDefaultCollectors := []string{eventsStatementsCollector, "global_status", "global_variables", "slave_status"}

	t.Run("no block at all defaults to the collectors Database Observability reads with default limit", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.Equal(t, wantDefaultCollectors, exporterArgs.SetCollectors)
		assert.ElementsMatch(t, wantDefaultCollectors, scraperNames(exporterArgs))
		assert.Equal(t, 100, exporterArgs.PerfSchemaEventsStatements.Limit)
		assert.Equal(t, 0, exporterArgs.PerfSchemaEventsStatements.TextLimit)
	})

	t.Run("block present with sub-block settings but set collectors untouched", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			prometheus_exporter {
				perf_schema.eventsstatements {
					limit = 50
				}
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.Equal(t, wantDefaultCollectors, exporterArgs.SetCollectors)
		assert.Equal(t, 50, exporterArgs.PerfSchemaEventsStatements.Limit)
		assert.Equal(t, 0, exporterArgs.PerfSchemaEventsStatements.TextLimit)
	})

	t.Run("explicit text_limit is kept", func(t *testing.T) {
		cfg := `data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			prometheus_exporter {
				perf_schema.eventsstatements {
					text_limit = 120
				}
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.Equal(t, 120, exporterArgs.PerfSchemaEventsStatements.TextLimit)
	})

	t.Run("explicit enabled_collectors wins outright", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			prometheus_exporter {
				set_collectors = ["global_status"]
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.Equal(t, []string{"global_status"}, exporterArgs.SetCollectors)
	})

	t.Run("explicit empty enabled_collectors treated as unset", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			prometheus_exporter {
				set_collectors = []
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.Equal(t, wantDefaultCollectors, exporterArgs.SetCollectors)
	})

	t.Run("disable_collectors removes a default collector", func(t *testing.T) {
		cfg := `
		data_source_name = "user:pass@tcp(localhost:3306)/db"
		forward_to = []
		prometheus_exporter {
			disable_collectors = ["perf_schema.eventsstatements"]
		}
	`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))

		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.ElementsMatch(t, []string{"global_status", "global_variables", "slave_status"}, scraperNames(exporterArgs))
	})

	t.Run("sub-block without limit preserves default limit", func(t *testing.T) {
		cfg := `data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			prometheus_exporter {
				perf_schema.eventsstatements {
				}
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.Equal(t, 100, exporterArgs.PerfSchemaEventsStatements.Limit)
	})

	t.Run("explicit empty set_collectors defaults to the default collectors", func(t *testing.T) {
		cfg := `data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			prometheus_exporter {
				set_collectors = []
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.Equal(t, 100, exporterArgs.PerfSchemaEventsStatements.Limit)
		assert.Equal(t, wantDefaultCollectors, exporterArgs.SetCollectors)
	})

	t.Run("collectors present in enable_collectors are added to the default collectors", func(t *testing.T) {
		cfg := `data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			prometheus_exporter {
				enable_collectors = ["perf_schema.eventswaits"]
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))

		exporterArgs := resolveExporterArgs(args.PrometheusExporter, args.ExcludeSchemas, args.IncludeSchemas)
		assert.Equal(t, 100, exporterArgs.PerfSchemaEventsStatements.Limit)
		assert.ElementsMatch(t,
			[]string{eventsStatementsCollector, "global_status", "global_variables", "slave_status", "perf_schema.eventswaits"},
			scraperNames(exporterArgs),
		)
	})

	t.Run("schema exclusions inherit top-level exclusions when nested exclusions are unset", func(t *testing.T) {
		userBlock := &PrometheusExporterArguments{
			PerfSchemaEventsStatements: exporter_mysql.PerfSchemaEventsStatements{
				Limit: 50,
			},
		}

		exporterArgs := resolveExporterArgs(userBlock, []string{"top_level"}, nil)

		assert.Equal(t, []string{
			"mysql", "performance_schema", "sys", "information_schema",
			"alloydbadmin", "alloydbmetadata", "azure_maintenance", "azure_sys", "cloudsqladmin", "rdsadmin",
			"top_level",
		}, exporterArgs.PerfSchemaEventsStatements.ExcludeSchemas)
		assert.Nil(t, userBlock.PerfSchemaEventsStatements.ExcludeSchemas)
	})

	t.Run("nested schema exclusions override custom top-level exclusions while preserving default exclusions", func(t *testing.T) {
		userBlock := &PrometheusExporterArguments{
			PerfSchemaEventsStatements: exporter_mysql.PerfSchemaEventsStatements{
				ExcludeSchemas: []string{"exporter_only"},
			},
		}

		exporterArgs := resolveExporterArgs(userBlock, []string{"top_level"}, nil)

		assert.Equal(t, []string{
			"mysql", "performance_schema", "sys", "information_schema",
			"alloydbadmin", "alloydbmetadata", "azure_maintenance", "azure_sys", "cloudsqladmin", "rdsadmin",
			"exporter_only",
		}, exporterArgs.PerfSchemaEventsStatements.ExcludeSchemas)
		assert.Equal(t, []string{"exporter_only"}, userBlock.PerfSchemaEventsStatements.ExcludeSchemas)
	})

	t.Run("explicit empty nested schema exclusions override custom top-level exclusions while preserving default exclusions", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to = []
			prometheus_exporter {
				perf_schema.eventsstatements {
					exclude_schemas = []
				}
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NotNil(t, args.PrometheusExporter)
		require.NotNil(t, args.PrometheusExporter.PerfSchemaEventsStatements.ExcludeSchemas)

		exporterArgs := resolveExporterArgs(args.PrometheusExporter, []string{"top_level"}, nil)

		assert.Equal(t, []string{
			"mysql", "performance_schema", "sys", "information_schema",
			"alloydbadmin", "alloydbmetadata", "azure_maintenance", "azure_sys", "cloudsqladmin", "rdsadmin",
		}, exporterArgs.PerfSchemaEventsStatements.ExcludeSchemas)
	})

	t.Run("schema exclusions preserve default schema exclusions without configuration", func(t *testing.T) {
		exporterArgs := resolveExporterArgs(nil, nil, nil)

		assert.Equal(t, []string{
			"mysql", "performance_schema", "sys", "information_schema",
			"alloydbadmin", "alloydbmetadata", "azure_maintenance", "azure_sys", "cloudsqladmin", "rdsadmin",
		}, exporterArgs.PerfSchemaEventsStatements.ExcludeSchemas)
	})

	t.Run("include_schemas removes matching default schema exclusions from exporter", func(t *testing.T) {
		exporterArgs := resolveExporterArgs(nil, defaultExcludedSchemas(), []string{"rdsadmin", "app_db"})

		assert.Equal(t, []string{
			"mysql", "performance_schema", "sys", "information_schema",
			"alloydbadmin", "alloydbmetadata", "azure_maintenance", "azure_sys", "cloudsqladmin",
		}, exporterArgs.PerfSchemaEventsStatements.ExcludeSchemas)
	})
}

// scraperNames returns the names of the scrapers that the embedded exporter
// enables for the given arguments.
func scraperNames(args exporter_mysql.Arguments) []string {
	var names []string
	for _, scraper := range mysqld_exporter.GetScrapers(args.Convert()) {
		names = append(names, scraper.Name())
	}
	return names
}

func Test_query_details_eventsstatements_different_limits_warning(t *testing.T) {
	t.Run("logs warning when query_details enabled, eventssttaements enabled, and limits differ", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 200},
			PrometheusExporter:    &PrometheusExporterArguments{PerfSchemaEventsStatements: exporter_mysql.PerfSchemaEventsStatements{Limit: 50}},
		}

		require.NoError(t, c.Update(args))

		assert.Contains(t, logs.String(), "query_details and prometheus_exporter perf_schema.eventsstatements limits differ")
		assert.Contains(t, logs.String(), "query_details_limit=200")
		assert.Contains(t, logs.String(), "eventsstatements_limit=50")
	})

	t.Run("does not log warning when query_details is disabled", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			DisableCollectors:     []string{collector.QueryDetailsCollector},
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 250},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter perf_schema.eventsstatements limits differ")
	})

	t.Run("does not log warning when embedded exporter is not used", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName: alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
				"__address__": "localhost:9104",
			})},
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 250},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter perf_schema.eventsstatements limits differ")
	})

	t.Run("does not log warning when eventsstatements is disabled", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 250},
			PrometheusExporter: &PrometheusExporterArguments{
				DisableCollectors: []string{eventsStatementsCollector},
			},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter perf_schema.eventsstatements limits differ")
	})

	t.Run("does not log warning when set_collectors excludes eventsstatements", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 250},
			PrometheusExporter: &PrometheusExporterArguments{
				SetCollectors: []string{"global_status"},
			},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter perf_schema.eventsstatements limits differ")
	})

	t.Run("does not log warning when limits match", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			// PrometheusExporter falls to default 100
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter perf_schema.eventsstatements limits differ")
	})
}

func Test_exclude_schemas_eventsstatements_mismatch_warning(t *testing.T) {
	t.Run("logs warning when nested exclude_schemas differs from top-level exclude_schemas", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			ExcludeSchemas:        []string{"top_level_schema"},
			PrometheusExporter: &PrometheusExporterArguments{
				PerfSchemaEventsStatements: exporter_mysql.PerfSchemaEventsStatements{
					Limit:          100,
					ExcludeSchemas: []string{"nested_schema"},
				},
			},
		}

		require.NoError(t, c.Update(args))

		assert.Contains(t, logs.String(), "exclude_schemas and prometheus_exporter perf_schema.eventsstatements exclude_schemas differ; prefer setting top-level exclude_schemas only")
	})

	t.Run("does not log warning when nested exclude_schemas is unset", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			ExcludeSchemas:        []string{"top_level_schema"},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "exclude_schemas and prometheus_exporter perf_schema.eventsstatements exclude_schemas differ")
	})

	t.Run("does not log warning when nested exclude_schemas resolves to the same set in different order", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			ExcludeSchemas:        []string{"schema_a", "schema_b"},
			PrometheusExporter: &PrometheusExporterArguments{
				PerfSchemaEventsStatements: exporter_mysql.PerfSchemaEventsStatements{
					Limit:          100,
					ExcludeSchemas: []string{"schema_b", "rdsadmin", "schema_a"},
				},
			},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "exclude_schemas and prometheus_exporter perf_schema.eventsstatements exclude_schemas differ")
	})

	t.Run("does not log warning when embedded exporter is not used", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName: alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
				"__address__": "localhost:9104",
			})},
			ExcludeSchemas: []string{"top_level_schema"},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "exclude_schemas and prometheus_exporter perf_schema.eventsstatements exclude_schemas differ")
	})

	t.Run("does not log warning when eventsstatements is disabled", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, errors.New("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		args := Arguments{
			DataSourceName:        alloytypes.Secret("user:pass@tcp(localhost:3306)/db"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			ExcludeSchemas:        []string{"top_level_schema"},
			PrometheusExporter: &PrometheusExporterArguments{
				DisableCollectors: []string{eventsStatementsCollector},
				PerfSchemaEventsStatements: exporter_mysql.PerfSchemaEventsStatements{
					ExcludeSchemas: []string{"nested_schema"},
				},
			},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "exclude_schemas and prometheus_exporter perf_schema.eventsstatements exclude_schemas differ")
	})
}

func TestValidate_IncludeAndExcludeSchemas(t *testing.T) {
	t.Run("rejects overlapping include_schemas and exclude_schemas", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to       = []
			include_schemas  = ["app_db", "shared_schema"]
			exclude_schemas  = ["other_schema", "shared_schema"]
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.EqualError(t, err, `include_schemas and exclude_schemas cannot both contain "shared_schema"`)
	})

	t.Run("accepts include_schemas overlapping default exclude_schemas when exclude_schemas is not overridden", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to       = []
			include_schemas  = ["app_db", "rdsadmin"]
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.Equal(t, []string{"app_db", "rdsadmin"}, args.IncludeSchemas)
	})

	t.Run("accepts include_schemas overlapping default exclude_schemas when exclude_schemas is overridden with other schemas", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to       = []
			include_schemas  = ["app_db", "rdsadmin"]
			exclude_schemas  = ["legacy_only"]
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.Equal(t, []string{"app_db", "rdsadmin"}, args.IncludeSchemas)
		require.Equal(t, []string{"legacy_only"}, args.ExcludeSchemas)
	})

	t.Run("rejects include_schemas overlapping always-excluded schemas", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to       = []
			include_schemas  = ["app_db", "information_schema"]
			exclude_schemas  = ["legacy_only"]
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.EqualError(t, err, `include_schemas and exclude_schemas cannot both contain "information_schema"`)
	})

	t.Run("accepts disjoint include_schemas and exclude_schemas", func(t *testing.T) {
		cfg := `
			data_source_name = "user:pass@tcp(localhost:3306)/db"
			forward_to       = []
			include_schemas  = ["app_db"]
			exclude_schemas  = ["legacy_db"]
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.Equal(t, []string{"app_db"}, args.IncludeSchemas)
		require.Equal(t, []string{"legacy_db"}, args.ExcludeSchemas)
	})
}

func newTestComponent(t *testing.T, openSQL func(string, string) (*sql.DB, error)) *Component {
	t.Helper()
	opts := cmp.Options{
		ID:             "test",
		Logger:         logging.NewSlogNop(),
		OnStateChange:  func(cmp.Exports) {},
		GetServiceData: testGetServiceData,
	}
	args := Arguments{
		DataSourceName: alloytypes.Secret("user:pass@tcp(127.0.0.1:3306)/db"),
		ForwardTo:      []loki.LogsReceiver{},
		Targets:        []discovery.Target{},
		DisableCollectors: []string{
			"query_details", "schema_details", "query_samples", "setup_consumers", "setup_actors", "explain_plans", "locks",
		},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}
	c := &Component{
		opts:    opts,
		args:    args,
		fanout:  loki.NewFanout(args.ForwardTo),
		handler: loki.NewLogsReceiver(),
		openSQL: openSQL,
	}
	c.storeInstances([]*dbInstance{{
		cfg:         databaseConfig{dsn: args.DataSourceName},
		instanceKey: "test-instance",
		baseTarget: discovery.NewTargetFromMap(map[string]string{
			"instance": "test-instance",
			"job":      "database_observability",
		}),
		registry:  prometheus.NewRegistry(),
		healthErr: atomic.NewString(""),
	}})
	return c
}
