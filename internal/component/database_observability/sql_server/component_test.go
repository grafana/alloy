package sql_server

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/grafana/ckit/peer"
	"github.com/grafana/ckit/shard"
	"github.com/grafana/loki/pkg/push"
	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cmp "github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/component/database_observability/sql_server/collector"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/service/cluster"
	http_service "github.com/grafana/alloy/internal/service/http"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
)

func Test_addLokiLabels(t *testing.T) {
	t.Run("add required labels to loki entries", func(t *testing.T) {
		handler := loki.NewCollectingHandler()
		defer handler.Stop()
		entryHandler := addLokiLabels(handler, "some-instance-key", "some-server-id-hash", nil)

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
			return len(handler.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		require.Len(t, handler.Received(), 1)
		assert.Equal(t, model.LabelSet{
			"job":       database_observability.JobName,
			"instance":  model.LabelValue("some-instance-key"),
			"server_id": model.LabelValue("some-server-id-hash"),
			"engine":    model.LabelValue(collector.EngineName),
		}, handler.Received()[0].Labels)
		assert.Equal(t, "some-message", handler.Received()[0].Line)
	})

	t.Run("per-instance rules run after the required labels", func(t *testing.T) {
		handler := loki.NewCollectingHandler()
		defer handler.Stop()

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

		entryHandler := addLokiLabels(handler, "some-instance-key", "abcdefgh", []*relabel.Config{&staticRule, &derivedRule})

		go func() {
			entryHandler.Chan() <- loki.Entry{
				Entry: push.Entry{
					Timestamp: time.Now(),
					Line:      "some-message",
				},
			}
		}()

		require.Eventually(t, func() bool {
			return len(handler.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		assert.Equal(t, model.LabelSet{
			"job":         database_observability.JobName,
			"instance":    model.LabelValue("some-instance-key"),
			"server_id":   model.LabelValue("abcdefgh"),
			"engine":      model.LabelValue(collector.EngineName),
			"environment": model.LabelValue("production"),
			"short_id":    model.LabelValue("abcd"),
		}, handler.Received()[0].Labels)
	})
}

func Test_parseCloudProvider(t *testing.T) {
	t.Run("parse aws cloud provider block", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "sqlserver://user:pass@localhost:1433"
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

		require.NotNil(t, args.CloudProvider)
		require.NotNil(t, args.CloudProvider.AWS)
		assert.Equal(t, "arn:aws:rds:some-region:some-account:db:some-db-instance", args.CloudProvider.AWS.ARN)
	})

	t.Run("parse azure cloud provider block with all fields", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "sqlserver://user:pass@localhost:1433"
		forward_to = []
		targets = []
		cloud_provider {
			azure {
				subscription_id = "sub-12345-abcde"
				resource_group  = "my-resource-group"
				server_name     = "my-sql-server"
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
		assert.Equal(t, "my-sql-server", args.CloudProvider.Azure.ServerName)
	})

	t.Run("parse azure cloud provider block without optional server_name", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "sqlserver://user:pass@localhost:1433"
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
		data_source_name = "sqlserver://user:pass@localhost:1433"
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
		data_source_name = "sqlserver://user:pass@localhost:1433"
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
		data_source_name = "sqlserver://user:pass@localhost:1433"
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

func TestQueryMetricsDefaults(t *testing.T) {
	var args Arguments
	args.SetToDefault()

	assert.Equal(t, 1*time.Minute, args.QueryMetricsArguments.CollectInterval)
	assert.Equal(t, 50, args.QueryMetricsArguments.StatementsLimit)
	assert.Equal(t, 1*time.Hour, args.QueryMetricsArguments.StatementsLookback)
}

func TestQueryTimeout(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		var args Arguments
		args.SetToDefault()

		assert.Equal(t, 30*time.Second, args.QueryTimeout)
	})

	t.Run("configuration is parsed", func(t *testing.T) {
		config := `
			data_source_name = "sqlserver://user:pass@localhost:1433"
			forward_to       = []
			query_timeout    = "15s"
		`

		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(config), &args))
		assert.Equal(t, 15*time.Second, args.QueryTimeout)
	})

	t.Run("non-positive value is rejected", func(t *testing.T) {
		var args Arguments
		args.SetToDefault()
		args.DataSourceName = "sqlserver://user:pass@localhost:1433?database=app"
		args.QueryTimeout = 0
		require.EqualError(t, args.Validate(), "query_timeout must be greater than zero")
	})
}

func TestQueryMetricsCannotBeDisabled(t *testing.T) {
	var gotExports cmp.Exports

	args := clusteringTestArgs()
	args.Clustering.Enabled = false
	args.Databases = args.Databases[:1]
	require.Contains(t, args.DisableCollectors, collector.QueryMetricsCollector)

	c, err := newComponent(clusteringTestOptions(t, &fakeCluster{ready: true}, &gotExports), args, func(_ string, _ string) (*sql.DB, error) {
		return clusteringTestMockDB(t, "system-a"), nil
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		c.mut.Lock()
		defer c.mut.Unlock()
		c.stopInstances(c.loadInstances())
	})

	instances := c.loadInstances()
	require.Len(t, instances, 1)
	var names []string
	for _, col := range instances[0].collectors {
		names = append(names, col.Name())
	}
	assert.Contains(t, names, collector.QueryMetricsCollector)
}

func TestServerMetricsEnabledByDefault(t *testing.T) {
	var args Arguments
	args.SetToDefault()

	collectors := enableOrDisableCollectors(args)
	assert.True(t, collectors[collector.ServerMetricsCollector])

	args.DisableCollectors = []string{collector.ServerMetricsCollector}
	collectors = enableOrDisableCollectors(args)
	assert.False(t, collectors[collector.ServerMetricsCollector])
}

func TestServerConfiguration(t *testing.T) {
	t.Run("defaults and enablement", func(t *testing.T) {
		var args Arguments
		args.SetToDefault()

		assert.Equal(t, 10*time.Minute, args.ServerConfigurationArguments.CollectInterval)
		assert.True(t, enableOrDisableCollectors(args)[collector.ServerConfigurationCollector])

		args.DisableCollectors = []string{collector.ServerConfigurationCollector}
		assert.False(t, enableOrDisableCollectors(args)[collector.ServerConfigurationCollector])
	})

	t.Run("configuration is parsed", func(t *testing.T) {
		config := `
			data_source_name = "sqlserver://user:pass@localhost:1433"
			forward_to       = []

			server_configuration {
				collect_interval = "5m"
			}
		`

		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(config), &args))
		assert.Equal(t, 5*time.Minute, args.ServerConfigurationArguments.CollectInterval)
	})

	t.Run("non-positive collect interval is rejected when enabled", func(t *testing.T) {
		var args Arguments
		args.SetToDefault()
		args.DataSourceName = "sqlserver://user:pass@localhost:1433"
		args.ServerConfigurationArguments.CollectInterval = 0

		require.ErrorContains(t, args.Validate(), "server_configuration.collect_interval")

		args.DisableCollectors = []string{collector.ServerConfigurationCollector}
		require.NoError(t, args.Validate())
	})
}

func TestValidateQueryMetrics(t *testing.T) {
	base := func() Arguments {
		var args Arguments
		args.SetToDefault()
		args.DataSourceName = "sqlserver://user:pass@localhost:1433?database=app"
		return args
	}

	t.Run("defaults are valid", func(t *testing.T) {
		args := base()
		require.NoError(t, args.Validate())
	})

	t.Run("non-positive collect_interval is rejected", func(t *testing.T) {
		args := base()
		args.QueryMetricsArguments.CollectInterval = 0
		require.ErrorContains(t, args.Validate(), "query_metrics.collect_interval")
	})

	t.Run("non-positive statements_limit is rejected", func(t *testing.T) {
		args := base()
		args.QueryMetricsArguments.StatementsLimit = 0
		require.ErrorContains(t, args.Validate(), "query_metrics.statements_limit")
	})

	t.Run("non-positive statements_lookback is rejected", func(t *testing.T) {
		args := base()
		args.QueryMetricsArguments.StatementsLookback = 0
		require.ErrorContains(t, args.Validate(), "query_metrics.statements_lookback")
	})

	t.Run("invalid values are rejected even when listed in disable_collectors", func(t *testing.T) {
		args := base()
		args.DisableCollectors = []string{collector.QueryMetricsCollector}
		args.QueryMetricsArguments.StatementsLimit = 0
		require.ErrorContains(t, args.Validate(), "query_metrics.statements_limit")
	})
}

func TestExplainPlansDefaults(t *testing.T) {
	var args Arguments
	args.SetToDefault()

	assert.Equal(t, 1*time.Minute, args.ExplainPlansArguments.CollectInterval)
}

func TestExplainPlansEnabledByDefault(t *testing.T) {
	var args Arguments
	args.SetToDefault()

	collectors := enableOrDisableCollectors(args)
	assert.True(t, collectors[collector.ExplainPlansCollector])

	args.DisableCollectors = []string{collector.ExplainPlansCollector}
	collectors = enableOrDisableCollectors(args)
	assert.False(t, collectors[collector.ExplainPlansCollector])
}

func TestValidateExplainPlans(t *testing.T) {
	base := func() Arguments {
		var args Arguments
		args.SetToDefault()
		args.DataSourceName = "sqlserver://user:pass@localhost:1433?database=app"
		return args
	}

	t.Run("defaults are valid", func(t *testing.T) {
		args := base()
		require.NoError(t, args.Validate())
	})

	t.Run("non-positive collect_interval is rejected", func(t *testing.T) {
		args := base()
		args.ExplainPlansArguments.CollectInterval = 0
		require.ErrorContains(t, args.Validate(), "explain_plans.collect_interval")
	})

	t.Run("invalid values are ignored when the collector is disabled", func(t *testing.T) {
		args := base()
		args.DisableCollectors = []string{collector.ExplainPlansCollector}
		args.ExplainPlansArguments.CollectInterval = 0
		require.NoError(t, args.Validate())
	})
}

func TestExplainPlansConfigParsing(t *testing.T) {
	exampleDBO11yAlloyConfig := `
		data_source_name = "sqlserver://user:pass@localhost:1433"
		forward_to       = []
		targets          = []
		explain_plans {
			collect_interval = "5m"
		}
	`

	var args Arguments
	err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
	require.NoError(t, err)
	assert.Equal(t, 5*time.Minute, args.ExplainPlansArguments.CollectInterval)
}

func TestHealthCheckDefaults(t *testing.T) {
	var args Arguments
	args.SetToDefault()

	assert.Equal(t, 1*time.Hour, args.HealthCheckArguments.CollectInterval)
}

func TestHealthCheckConfigParsing(t *testing.T) {
	exampleDBO11yAlloyConfig := `
		data_source_name = "sqlserver://user:pass@localhost:1433"
		forward_to       = []
		targets          = []
		health_check {
			collect_interval = "5m"
		}
	`

	var args Arguments
	err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
	require.NoError(t, err)
	assert.Equal(t, 5*time.Minute, args.HealthCheckArguments.CollectInterval)
}

func TestValidateHealthCheck(t *testing.T) {
	base := func() Arguments {
		var args Arguments
		args.SetToDefault()
		args.DataSourceName = "sqlserver://user:pass@localhost:1433?database=app"
		return args
	}

	t.Run("defaults are valid", func(t *testing.T) {
		args := base()
		require.NoError(t, args.Validate())
	})

	t.Run("non-positive collect_interval is rejected", func(t *testing.T) {
		args := base()
		args.HealthCheckArguments.CollectInterval = 0
		require.ErrorContains(t, args.Validate(), "health_check.collect_interval")
	})
}

func TestQuerySamplesDefaults(t *testing.T) {
	var args Arguments
	args.SetToDefault()

	assert.Equal(t, 10*time.Second, args.QuerySamplesArguments.CollectInterval)
	assert.False(t, args.QuerySamplesArguments.DisableQueryRedaction)
	assert.Equal(t, time.Duration(0), args.QuerySamplesArguments.SampleMinDuration)
	assert.Equal(t, time.Millisecond, args.QuerySamplesArguments.WaitEventMinDuration)
	assert.Equal(t, 5, args.QuerySamplesArguments.MaxSamplesPerQuery)
	assert.Equal(t, 50, args.QuerySamplesArguments.MaxSamplesPerCollect)
	assert.True(t, args.ExcludeCurrentUser)
	assert.Equal(t, []string{
		"azuresu",
		"cloudsqladmin",
		"db-o11y",
		"rdsadmin",
	}, args.ExcludeUsers)
}

func TestQuerySamplesEnabledByDefault(t *testing.T) {
	var args Arguments
	args.SetToDefault()

	collectors := enableOrDisableCollectors(args)
	assert.True(t, collectors[collector.QuerySamplesCollector])

	args.DisableCollectors = []string{collector.QuerySamplesCollector}
	collectors = enableOrDisableCollectors(args)
	assert.False(t, collectors[collector.QuerySamplesCollector])
}

func TestValidateQuerySamples(t *testing.T) {
	base := func() Arguments {
		var args Arguments
		args.SetToDefault()
		args.DataSourceName = "sqlserver://user:pass@localhost:1433?database=app"
		return args
	}

	t.Run("defaults are valid", func(t *testing.T) {
		args := base()
		require.NoError(t, args.Validate())
	})

	t.Run("non-positive collect_interval is rejected", func(t *testing.T) {
		args := base()
		args.QuerySamplesArguments.CollectInterval = 0
		require.ErrorContains(t, args.Validate(), "query_samples.collect_interval")
	})

	t.Run("negative sample_min_duration is rejected", func(t *testing.T) {
		args := base()
		args.QuerySamplesArguments.SampleMinDuration = -time.Millisecond
		require.ErrorContains(t, args.Validate(), "query_samples.sample_min_duration")
	})

	t.Run("negative wait_event_min_duration is rejected", func(t *testing.T) {
		args := base()
		args.QuerySamplesArguments.WaitEventMinDuration = -time.Millisecond
		require.ErrorContains(t, args.Validate(), "query_samples.wait_event_min_duration")
	})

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

	t.Run("invalid values are ignored when disabled", func(t *testing.T) {
		args := base()
		args.DisableCollectors = []string{collector.QuerySamplesCollector}
		args.QuerySamplesArguments.CollectInterval = 0
		args.QuerySamplesArguments.SampleMinDuration = -time.Second
		args.QuerySamplesArguments.WaitEventMinDuration = -time.Second
		args.QuerySamplesArguments.MaxSamplesPerQuery = -1
		args.QuerySamplesArguments.MaxSamplesPerCollect = -1
		require.NoError(t, args.Validate())
	})
}

func TestQuerySamplesConfigParsing(t *testing.T) {
	config := `
		data_source_name     = "sqlserver://user:pass@localhost:1433"
		forward_to           = []
		include_schemas      = ["dbo", "sales"]
		include_databases    = ["orders_db"]
		include_users        = ["app_writer"]
		exclude_users        = ["app_reader", "batch_user"]
		exclude_current_user = false
		query_samples {
			collect_interval        = "5s"
			disable_query_redaction = true
			sample_min_duration     = "25ms"
			wait_event_min_duration = "5ms"
			max_samples_per_query   = 10
			max_samples_per_collect = 100
		}
	`

	var args Arguments
	require.NoError(t, syntax.Unmarshal([]byte(config), &args))
	assert.Equal(t, 5*time.Second, args.QuerySamplesArguments.CollectInterval)
	assert.True(t, args.QuerySamplesArguments.DisableQueryRedaction)
	assert.Equal(t, 25*time.Millisecond, args.QuerySamplesArguments.SampleMinDuration)
	assert.Equal(t, 5*time.Millisecond, args.QuerySamplesArguments.WaitEventMinDuration)
	assert.Equal(t, 10, args.QuerySamplesArguments.MaxSamplesPerQuery)
	assert.Equal(t, 100, args.QuerySamplesArguments.MaxSamplesPerCollect)
	assert.Equal(t, []string{"dbo", "sales"}, args.IncludeSchemas)
	assert.Equal(t, []string{"orders_db"}, args.IncludeDatabases)
	assert.Equal(t, []string{"app_writer"}, args.IncludeUsers)
	assert.Equal(t, []string{"app_reader", "batch_user"}, args.ExcludeUsers)
	assert.False(t, args.ExcludeCurrentUser)
}

func TestValidate_IncludeAndExcludeOverlap(t *testing.T) {
	t.Run("rejects overlapping include_schemas and exclude_schemas case-insensitively", func(t *testing.T) {
		config := `
			data_source_name = "sqlserver://user:pass@localhost:1433"
			forward_to       = []
			include_schemas  = ["dbo", "Shared"]
			exclude_schemas  = ["shared"]
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(config), &args)
		require.EqualError(t, err, `include_schemas and exclude_schemas cannot both contain "Shared"`)
	})

	t.Run("rejects overlapping include_databases and exclude_databases case-insensitively", func(t *testing.T) {
		config := `
			data_source_name  = "sqlserver://user:pass@localhost:1433"
			forward_to        = []
			include_databases = ["Orders_DB"]
			exclude_databases = ["orders_db"]
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(config), &args)
		require.EqualError(t, err, `include_databases and exclude_databases cannot both contain "Orders_DB"`)
	})

	t.Run("rejects overlapping include_users and exclude_users case-insensitively", func(t *testing.T) {
		config := `
			data_source_name = "sqlserver://user:pass@localhost:1433"
			forward_to       = []
			include_users    = ["App_User"]
			exclude_users    = ["app_user"]
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(config), &args)
		require.EqualError(t, err, `include_users and exclude_users cannot both contain "App_User"`)
	})

	t.Run("rejects include_schemas overlapping always-excluded schemas case-insensitively", func(t *testing.T) {
		for _, excluded := range []string{"sys", "SYS", "information_schema", "INFORMATION_SCHEMA"} {
			config := `
				data_source_name = "sqlserver://user:pass@localhost:1433"
				forward_to       = []
				include_schemas  = ["dbo", "` + excluded + `"]
			`
			var args Arguments
			err := syntax.Unmarshal([]byte(config), &args)
			require.EqualError(t, err, `include_schemas and exclude_schemas cannot both contain "`+excluded+`"`)
		}
	})

	t.Run("rejects include_databases overlapping always-excluded databases case-insensitively", func(t *testing.T) {
		for _, excluded := range []string{"Master", "tempdb"} {
			config := `
				data_source_name  = "sqlserver://user:pass@localhost:1433"
				forward_to        = []
				include_databases = ["orders_db", "` + excluded + `"]
			`
			var args Arguments
			err := syntax.Unmarshal([]byte(config), &args)
			require.EqualError(t, err, `include_databases and exclude_databases cannot both contain "`+excluded+`"`)
		}
	})

	t.Run("accepts include lists overriding default exclusions when not explicitly excluded", func(t *testing.T) {
		config := `
			data_source_name  = "sqlserver://user:pass@localhost:1433"
			forward_to        = []
			include_schemas   = ["dbo", "rdsadmin"]
			include_databases = ["orders_db", "RDSAdmin"]
			include_users     = ["app_user", "RDSAdmin"]
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(config), &args))
		require.Equal(t, []string{"dbo", "rdsadmin"}, args.IncludeSchemas)
		require.Equal(t, []string{"orders_db", "RDSAdmin"}, args.IncludeDatabases)
		require.Equal(t, []string{"app_user", "RDSAdmin"}, args.IncludeUsers)
	})
}

func TestResolveExcludeUsers(t *testing.T) {
	t.Run("merges default users and original login without mutating configured users", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		configured := []string{"app_reader"}
		mock.ExpectQuery(collector.SelectOriginalLogin).
			WillReturnRows(sqlmock.NewRows([]string{"original_login"}).AddRow("alloy_monitor"))

		effective, err := resolveExcludeUsers(context.Background(), db, defaultQueryTimeout, configured, nil, true)
		require.NoError(t, err)
		assert.Equal(t, []string{"azuresu", "cloudsqladmin", "db-o11y", "rdsadmin", "app_reader", "alloy_monitor"}, effective)
		assert.Equal(t, []string{"app_reader"}, configured)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("preserves differently cased login names", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		mock.ExpectQuery(collector.SelectOriginalLogin).
			WillReturnRows(sqlmock.NewRows([]string{"original_login"}).AddRow("Alloy_Monitor"))

		effective, err := resolveExcludeUsers(context.Background(), db, defaultQueryTimeout, []string{"alloy_monitor"}, nil, true)
		require.NoError(t, err)
		assert.Equal(t, []string{"azuresu", "cloudsqladmin", "db-o11y", "rdsadmin", "alloy_monitor", "Alloy_Monitor"}, effective)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("disabled skips original login query while keeping default users", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		effective, err := resolveExcludeUsers(context.Background(), db, defaultQueryTimeout, []string{"app_reader"}, nil, false)
		require.NoError(t, err)
		assert.Equal(t, []string{"azuresu", "cloudsqladmin", "db-o11y", "rdsadmin", "app_reader"}, effective)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("include_users removes matching default excluded user", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		effective, err := resolveExcludeUsers(context.Background(), db, defaultQueryTimeout, defaultExcludedUsers(), []string{"RDSAdmin"}, false)
		require.NoError(t, err)
		assert.Equal(t, []string{"azuresu", "cloudsqladmin", "db-o11y"}, effective)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query failure is wrapped", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		mock.ExpectQuery(collector.SelectOriginalLogin).WillReturnError(errors.New("permission denied"))
		_, err = resolveExcludeUsers(context.Background(), db, defaultQueryTimeout, nil, nil, true)
		require.ErrorContains(t, err, "failed to query original login")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestConnectAndStartCollectorsFailsWhenCurrentUserCannotBeResolved(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true), sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery("SELECT " + collector.QueryMarker + " 1").WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(1))
	mock.ExpectQuery(collector.SelectServerInfo).
		WillReturnRows(sqlmock.NewRows([]string{"server_name", "machine_name", "instance_name", "product_version", "product_level", "product_build", "engine_edition", "compatibility_level"}).
			AddRow("server", "machine", nil, "16.0", "RTM", "1000", 3, "160"))
	mock.ExpectQuery(collector.SelectOriginalLogin).WillReturnError(errors.New("permission denied"))

	var args Arguments
	args.SetToDefault()
	args.ExcludeCurrentUser = true
	c := &Component{
		args: args,
		openSQL: func(_, _ string) (*sql.DB, error) {
			return db, nil
		},
	}
	inst := &dbInstance{}
	c.storeInstances([]*dbInstance{inst})

	err = c.connectAndStartCollectors(context.Background(), inst)
	require.ErrorContains(t, err, "failed to resolve current login for query_samples user exclusion")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestValidateDatabaseInstance(t *testing.T) {
	t.Run("multiple database_instance blocks with distinct servers is valid", func(t *testing.T) {
		cfg := `
		forward_to = []
		database_instance "one" {
			data_source_name = "sqlserver://user:pass@host-one:1433?database=db1"
		}
		database_instance "two" {
			data_source_name = "sqlserver://user:pass@host-two:1433?database=db2"
		}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NoError(t, args.Validate())
		require.Len(t, args.Databases, 2)
	})

	t.Run("legacy single-DSN form without database_instance blocks is still valid", func(t *testing.T) {
		cfg := `
		data_source_name = "sqlserver://user:pass@localhost:1433"
		forward_to = []
		targets = []
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NoError(t, args.Validate())
	})

	t.Run("neither data_source_name nor database_instance blocks is rejected", func(t *testing.T) {
		cfg := `
		forward_to = []
		`
		var args Arguments
		require.ErrorContains(t, syntax.Unmarshal([]byte(cfg), &args), "one of data_source_name or database_instance blocks must be set")
	})

	t.Run("empty top-level data_source_name is rejected", func(t *testing.T) {
		cfg := `
		data_source_name = ""
		forward_to = []
		`
		var args Arguments
		require.ErrorContains(t, syntax.Unmarshal([]byte(cfg), &args), "one of data_source_name or database_instance blocks must be set")
	})

	t.Run("top-level data_source_name and database_instance blocks are mutually exclusive", func(t *testing.T) {
		args := Arguments{
			DataSourceName: "sqlserver://user:pass@host-one:1433?database=db1",
			Databases: []DatabaseArguments{
				{Name: "one", DataSourceName: "sqlserver://user:pass@host-one:1433?database=db1"},
			},
		}
		require.ErrorContains(t, args.Validate(), "data_source_name and database_instance blocks are mutually exclusive")
	})

	t.Run("top-level targets and database_instance blocks are mutually exclusive", func(t *testing.T) {
		args := Arguments{
			Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{"foo": "bar"})},
			Databases: []DatabaseArguments{
				{Name: "one", DataSourceName: "sqlserver://user:pass@host-one:1433?database=db1"},
			},
		}
		require.ErrorContains(t, args.Validate(), "targets and database_instance blocks are mutually exclusive")
	})

	t.Run("top-level cloud_provider and database_instance blocks are mutually exclusive", func(t *testing.T) {
		args := Arguments{
			CloudProvider: &CloudProvider{AWS: &AWSCloudProviderInfo{ARN: "some-arn"}},
			Databases: []DatabaseArguments{
				{Name: "one", DataSourceName: "sqlserver://user:pass@host-one:1433?database=db1"},
			},
		}
		require.ErrorContains(t, args.Validate(), "cloud_provider and database_instance blocks are mutually exclusive")
	})

	t.Run("duplicate database_instance labels are rejected", func(t *testing.T) {
		args := Arguments{
			Databases: []DatabaseArguments{
				{Name: "one", DataSourceName: "sqlserver://user:pass@host-one:1433?database=db1"},
				{Name: "one", DataSourceName: "sqlserver://user:pass@host-two:1433?database=db2"},
			},
		}
		require.ErrorContains(t, args.Validate(), `duplicate database_instance block label "one"`)
	})

	t.Run("database_instance blocks for the same server are rejected", func(t *testing.T) {
		tests := []struct {
			name    string
			dsns    [2]string
			wantErr string
		}{
			{
				name:    "different databases on one server",
				dsns:    [2]string{"sqlserver://user:pass@same-host:1433?database=orders", "sqlserver://user:pass@SAME-HOST?database=billing"},
				wantErr: `database_instance blocks "one" and "two" resolve to the same server "same-host:1433": use one database_instance block per server, with discover_databases = true to monitor all of its databases; on Azure SQL Database, where discover_databases has no effect, connect to each database through its logical server host name, such as <server>.database.windows.net, instead of a custom DNS name, an IP address, or a failover group listener`,
			},
			{
				name:    "named instance with an explicit port and the same host and port",
				dsns:    [2]string{`server=same-host\SQLEXPRESS;port=1433;user id=user;password=pass;database=orders`, "sqlserver://user:pass@same-host:1433?database=billing"},
				wantErr: `database_instance blocks "one" and "two" resolve to the same server "same-host:1433": use one database_instance block per server, with discover_databases = true to monitor all of its databases; on Azure SQL Database, where discover_databases has no effect, connect to each database through its logical server host name, such as <server>.database.windows.net, instead of a custom DNS name, an IP address, or a failover group listener`,
			},
			{
				name:    "the same azure sql database",
				dsns:    [2]string{"sqlserver://user:pass@shop.database.windows.net?database=orders", "sqlserver://user:pass@SHOP.database.windows.net:1433?database=ORDERS"},
				wantErr: `database_instance blocks "one" and "two" select the same Azure SQL Database "shop.database.windows.net:1433/orders": use one database_instance block per database`,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				args := Arguments{
					Databases: []DatabaseArguments{
						{Name: "one", DataSourceName: alloytypes.Secret(tt.dsns[0])},
						{Name: "two", DataSourceName: alloytypes.Secret(tt.dsns[1])},
					},
				}
				require.EqualError(t, args.Validate(), tt.wantErr)
			})
		}
	})

	t.Run("database_instance blocks for different azure sql databases on one logical server are valid", func(t *testing.T) {
		cfg := `
		forward_to = []
		discover_databases = true
		database_instance "orders" {
			data_source_name = "sqlserver://user:pass@shop.database.windows.net?database=orders"
		}
		database_instance "billing" {
			data_source_name = "sqlserver://user:pass@shop.database.windows.net?database=billing"
		}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NoError(t, args.Validate())
		assert.True(t, args.DiscoverDatabases)
	})

	t.Run("database_instance blocks for named instances on the same host are valid", func(t *testing.T) {
		cfg := `
		forward_to = []
		database_instance "one" {
			data_source_name = "sqlserver://user:pass@same-host/INSTANCE_ONE?database=same-db"
		}
		database_instance "two" {
			data_source_name = "sqlserver://user:pass@same-host/INSTANCE_TWO?database=same-db"
		}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NoError(t, args.Validate())
		require.Len(t, args.Databases, 2)
	})

	t.Run("invalid database_instance label is rejected", func(t *testing.T) {
		args := Arguments{
			Databases: []DatabaseArguments{
				{Name: "1-invalid", DataSourceName: "sqlserver://user:pass@host-one:1433?database=db1"},
			},
		}
		require.ErrorContains(t, args.Validate(), "must be a valid identifier")
	})

	t.Run("parse relabel rules", func(t *testing.T) {
		cfg := `
		forward_to = []
		database_instance "one" {
			data_source_name = "sqlserver://user:pass@host-one:1433?database=db1"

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
		database_instance "two" {
			data_source_name = "sqlserver://user:pass@host-two:1433?database=db2"
		}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NoError(t, args.Validate())

		require.Len(t, args.Databases[0].Rules, 2)
		assert.Equal(t, "environment", args.Databases[0].Rules[0].TargetLabel)
		assert.Equal(t, "production", args.Databases[0].Rules[0].Replacement)
		// The defaults of a relabel rule are applied per block.
		assert.Equal(t, relabel.Replace, args.Databases[0].Rules[0].Action)
		assert.Equal(t, "(.*)", args.Databases[0].Rules[0].Regex.String())

		assert.Equal(t, []string{"server_id"}, args.Databases[0].Rules[1].SourceLabels)
		assert.Equal(t, "(.{8}).*", args.Databases[0].Rules[1].Regex.String())

		assert.Empty(t, args.Databases[1].Rules)

		// The rules reach the per-instance config that drives both paths.
		cfgs := args.databaseConfigs()
		require.Len(t, cfgs, 2)
		assert.Len(t, cfgs[0].rules, 2)
		assert.Empty(t, cfgs[1].rules)
	})

	t.Run("a rule must not overwrite a reserved label", func(t *testing.T) {
		cfg := `
		forward_to = []
		database_instance "one" {
			data_source_name = "sqlserver://user:pass@host-one:1433?database=db1"

			rule {
				target_label = "server_id"
				replacement  = "mine"
			}
		}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `database_instance "one": rule 1: target_label "server_id" is reserved`)
	})

	t.Run("a rule must not use a filtering action", func(t *testing.T) {
		cfg := `
		forward_to = []
		database_instance "one" {
			data_source_name = "sqlserver://user:pass@host-one:1433?database=db1"

			rule {
				action        = "drop"
				source_labels = ["op"]
				regex         = "query_sample"
			}
		}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `database_instance "one": rule 1: action "drop" isn't supported`)
	})

	t.Run("a labeldrop rule must not remove a reserved label", func(t *testing.T) {
		cfg := `
		forward_to = []
		database_instance "one" {
			data_source_name = "sqlserver://user:pass@host-one:1433?database=db1"

			rule {
				action = "labeldrop"
				regex  = "server_.*"
			}
		}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, `database_instance "one": rule 1: labeldrop regex "server_.*" matches reserved label "server_id"`)
	})
}

func TestInstanceKey(t *testing.T) {
	tests := []struct {
		name     string
		dsn      string
		expected string
	}{
		{
			name:     "url form with explicit port",
			dsn:      "sqlserver://user:pass@products-db:1433?database=products",
			expected: "products-db:1433/products",
		},
		{
			name:     "url form without port defaults to 1433",
			dsn:      "sqlserver://user:pass@products-db?database=products",
			expected: "products-db:1433/products",
		},
		{
			name:     "ado form",
			dsn:      "server=products-db;port=1434;user id=user;password=pass;database=products",
			expected: "products-db:1434/products",
		},
		{
			name:     "url form named instance",
			dsn:      "sqlserver://user:pass@products-db/SQLEXPRESS?database=products",
			expected: `products-db\SQLEXPRESS/products`,
		},
		{
			name:     "ado form named instance",
			dsn:      `server=products-db\SQLEXPRESS;user id=user;password=pass;database=products`,
			expected: `products-db\SQLEXPRESS/products`,
		},
		{
			name:     "named instance with explicit port",
			dsn:      `server=products-db\SQLEXPRESS;port=1434;user id=user;password=pass;database=products`,
			expected: `products-db\SQLEXPRESS:1434/products`,
		},
		{
			name:     "host defaults to localhost",
			dsn:      "sqlserver://user:pass@?database=products",
			expected: "localhost:1433/products",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := instanceKey(tt.dsn)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, got)
		})
	}

	t.Run("named instances on the same host have distinct keys", func(t *testing.T) {
		one, err := instanceKey(`server=products-db\INSTANCE_ONE;user id=user;password=pass;database=products`)
		require.NoError(t, err)
		two, err := instanceKey(`server=products-db\INSTANCE_TWO;user id=user;password=pass;database=products`)
		require.NoError(t, err)
		assert.NotEqual(t, one, two)
	})

	t.Run("invalid dsn returns an error", func(t *testing.T) {
		_, err := instanceKey("sqlserver://user:pass@products-db:not-a-port")
		require.Error(t, err)
	})
}

func TestServerKey(t *testing.T) {
	tests := []struct {
		name     string
		dsn      string
		expected string
	}{
		{
			name:     "default port",
			dsn:      "sqlserver://user:pass@products-db?database=products",
			expected: "products-db:1433",
		},
		{
			name:     "host and instance compare case-insensitively",
			dsn:      `server=Products-DB\SQLExpress;user id=user;password=pass;database=products`,
			expected: `products-db\sqlexpress`,
		},
		{
			name:     "named instance with explicit port is keyed by the port",
			dsn:      `server=products-db\SQLEXPRESS;port=1434;user id=user;password=pass;database=products`,
			expected: "products-db:1434",
		},
		{
			name:     "azure sql database public endpoint",
			dsn:      "sqlserver://user:pass@orders.database.windows.net?database=Orders",
			expected: "orders.database.windows.net:1433/orders",
		},
		{
			name:     "azure sql database private endpoint",
			dsn:      "sqlserver://user:pass@orders.privatelink.database.windows.net?database=orders",
			expected: "orders.privatelink.database.windows.net:1433/orders",
		},
		{
			name:     "azure sql database in the us government cloud",
			dsn:      "sqlserver://user:pass@orders.database.usgovcloudapi.net?database=orders",
			expected: "orders.database.usgovcloudapi.net:1433/orders",
		},
		{
			name:     "azure sql database in the china cloud",
			dsn:      "sqlserver://user:pass@orders.database.chinacloudapi.cn?database=orders",
			expected: "orders.database.chinacloudapi.cn:1433/orders",
		},
		{
			name:     "azure sql managed instance private endpoint",
			dsn:      "sqlserver://user:pass@orders-mi.0a1b2c3d4e5f.database.windows.net?database=orders",
			expected: "orders-mi.0a1b2c3d4e5f.database.windows.net:1433",
		},
		{
			name:     "azure sql managed instance public endpoint",
			dsn:      "sqlserver://user:pass@orders-mi.public.0a1b2c3d4e5f.database.windows.net:3342?database=orders",
			expected: "orders-mi.public.0a1b2c3d4e5f.database.windows.net:3342",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := serverKey(tt.dsn)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, got)
		})
	}
}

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
	clusterKeyDB1 = shard.StringKey("127.0.0.1:1433")
	clusterKeyDB2 = shard.StringKey("127.0.0.2:1433")
)

func clusteringTestOptions(t *testing.T, fake *fakeCluster, gotExports *cmp.Exports) cmp.Options {
	t.Helper()

	return cmp.Options{
		ID:     "test.sql_server",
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

// clusteringTestArgs returns a two-database config with every collector that
// can be disabled disabled (so connecting needs nothing beyond a ping and the
// server-info query) and clustering enabled.
func clusteringTestArgs() Arguments {
	return Arguments{
		Databases: []DatabaseArguments{
			{Name: "db1", DataSourceName: "sqlserver://user:pass@127.0.0.1:1433?database=db1"},
			{Name: "db2", DataSourceName: "sqlserver://user:pass@127.0.0.2:1433?database=db2"},
		},
		QueryTimeout:          10 * time.Second,
		DisableCollectors:     []string{"schema_details", "server_configuration", "server_metrics", "query_metrics", "query_samples", "query_details", "explain_plans"},
		Clustering:            cluster.ComponentBlock{Enabled: true},
		QueryMetricsArguments: defaultArguments().QueryMetricsArguments,
		HealthCheckArguments:  HealthCheckArguments{CollectInterval: 1 * time.Hour},
	}
}

// clusteringTestMockDB returns a *sql.DB that satisfies exactly what
// connectAndStartCollectors needs when every collector that can be disabled
// is disabled: a successful ping and the server-info query. The always-on
// ConnectionInfo collector issues no queries of its own. The statements of
// the always-on query_metrics and health_check collectors run in the
// background and aren't expected, so they fail and are only logged.
func clusteringTestMockDB(t *testing.T, serverName string) *sql.DB {
	return componentTestMockDB(t, serverName, nil)
}

func componentTestMockDB(t *testing.T, serverName string, instanceName any) *sql.DB {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true), sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery("SELECT " + collector.QueryMarker + " 1").WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(1))
	mock.ExpectQuery(collector.SelectServerInfo).
		WillReturnRows(sqlmock.NewRows([]string{"server_name", "machine_name", "instance_name", "product_version", "product_level", "product_build", "engine_edition", "compatibility_level"}).
			AddRow(serverName, "machine", instanceName, "16.0", "RTM", "1000", 3, "160"))
	return db
}

func TestGenerateServerID(t *testing.T) {
	tests := []struct {
		name         string
		instanceName string
		expected     string
	}{
		{
			name:         "default instance preserves the legacy server ID",
			instanceName: "",
			expected:     "d2334b3fc946b6ae794406680d0dad15709fe7e70c75f5b89f2270a0f3de78f3",
		},
		{
			name:         "named instance is included in the server ID",
			instanceName: "INSTANCE",
			expected:     "6f7b4bc17cfee580f2f4e5d098432bdab8707acefb8999920ff8779b132decae",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, generateServerID("server", "machine", tt.instanceName))
		})
	}
}

func TestSqlServer_NamedInstancesHaveDistinctServerIDs(t *testing.T) {
	args := Arguments{
		Databases: []DatabaseArguments{
			{Name: "one", DataSourceName: "sqlserver://user:pass@same-host/INST_ONE?database=db1"},
			{Name: "two", DataSourceName: "sqlserver://user:pass@same-host/INST_TWO?database=db1"},
		},
		QueryTimeout:          10 * time.Second,
		DisableCollectors:     []string{"schema_details", "server_configuration", "server_metrics", "query_metrics", "query_samples", "query_details", "explain_plans"},
		QueryMetricsArguments: defaultArguments().QueryMetricsArguments,
		HealthCheckArguments:  HealthCheckArguments{CollectInterval: 1 * time.Hour},
	}
	require.NoError(t, args.Validate())

	var gotExports cmp.Exports
	dbOne := componentTestMockDB(t, "same-host", "INST_ONE")
	dbTwo := componentTestMockDB(t, "same-host", "INST_TWO")

	_, err := newComponent(clusteringTestOptions(t, &fakeCluster{ready: true}, &gotExports), args, func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "INST_ONE") {
			return dbOne, nil
		}
		return dbTwo, nil
	})
	require.NoError(t, err)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 2)

	serverIDOne, _ := exported.Targets[0].Get("server_id")
	serverIDTwo, _ := exported.Targets[1].Get("server_id")
	assert.NotEmpty(t, serverIDOne)
	assert.NotEmpty(t, serverIDTwo)
	assert.NotEqual(t, serverIDOne, serverIDTwo)
}

// TestSqlServer_PerInstanceRules_Targets checks that the rules of a
// database_instance block are applied to that instance's exported target only,
// and that they run after the component's own relabeling rules.
func TestSqlServer_PerInstanceRules_Targets(t *testing.T) {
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

	args := clusteringTestArgs()
	args.Clustering.Enabled = false
	args.Databases[0].Rules = []*relabel.Config{&envRule, &shortIDRule}
	args.Databases[1].Rules = []*relabel.Config{&stagingRule}
	require.NoError(t, args.Validate())

	var gotExports cmp.Exports
	dbA := clusteringTestMockDB(t, "system-a")
	dbB := clusteringTestMockDB(t, "system-b")

	_, err := newComponent(clusteringTestOptions(t, &fakeCluster{ready: true}, &gotExports), args, func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "database=db1") {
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
	// per-instance rules ran after the component's own.
	serverIDA, _ := exported.Targets[0].Get("server_id")
	require.Len(t, serverIDA, 64, "server_id should be a sha256 hex digest")
	shortIDA, _ := exported.Targets[0].Get("short_id")
	assert.Equal(t, serverIDA[:8], shortIDA)

	// The second instance has its own rules, and not those of the first.
	envB, _ := exported.Targets[1].Get("environment")
	assert.Equal(t, "staging", envB)
	_, hasShortIDB := exported.Targets[1].Get("short_id")
	assert.False(t, hasShortIDB, "short_id should only be set on the instance whose rule sets it")
}

func TestSqlServer_Clustering_DistributesDatabases(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := clusteringTestMockDB(t, "system-a")
	var connected []string
	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		connected = append(connected, dsn)
		return dbA, nil
	})
	require.NoError(t, err)

	// Only the owned database runs and connects.
	instances := c.loadInstances()
	require.Len(t, instances, 1)
	assert.Equal(t, "127.0.0.1:1433/db1", instances[0].instanceKey)
	require.Len(t, connected, 1)
	assert.Equal(t, "sqlserver://user:pass@127.0.0.1:1433?app+name=grafana%3Aalloy%3Adatabase_observability&database=db1", connected[0])

	// Only the owned database exports its target.
	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 1)
	instance, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "127.0.0.1:1433/db1", instance)
}

func TestSqlServer_Clustering_AzureSQLDatabasesAreOwnedIndependently(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{
		shard.StringKey("shop.database.windows.net:1433/orders"):  true,
		shard.StringKey("shop.database.windows.net:1433/billing"): false,
	}}
	var gotExports cmp.Exports

	args := clusteringTestArgs()
	args.Databases = []DatabaseArguments{
		{Name: "orders", DataSourceName: "sqlserver://user:pass@shop.database.windows.net?database=orders"},
		{Name: "billing", DataSourceName: "sqlserver://user:pass@shop.database.windows.net?database=billing"},
	}
	require.NoError(t, args.Validate())

	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), args, func(_ string, _ string) (*sql.DB, error) {
		return clusteringTestMockDB(t, "shop"), nil
	})
	require.NoError(t, err)

	instances := c.loadInstances()
	require.Len(t, instances, 1)
	assert.Equal(t, "shop.database.windows.net:1433/orders", instances[0].instanceKey)
}

func TestSqlServer_Clustering_NotReadyOwnsNothing(t *testing.T) {
	// The hash owns both databases, so only the readiness gate can produce
	// zero instances: this pins the Ready() check specifically.
	fake := &fakeCluster{ready: false, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: true}}
	var gotExports cmp.Exports

	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, _ string) (*sql.DB, error) {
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

func TestSqlServer_Clustering_DisabledOwnsEverything(t *testing.T) {
	// The cluster owns nothing locally, but with the clustering block
	// disabled the component must ignore it entirely.
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{}}
	var gotExports cmp.Exports

	args := clusteringTestArgs()
	args.Clustering.Enabled = false

	dbA := clusteringTestMockDB(t, "system-a")
	dbB := clusteringTestMockDB(t, "system-b")
	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), args, func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "database=db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	assert.Len(t, c.loadInstances(), 2)
}

func TestSqlServer_Clustering_ReconcileOnOwnershipChange(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := clusteringTestMockDB(t, "system-a")
	dbB := clusteringTestMockDB(t, "system-b")
	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "database=db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	before := c.loadInstances()
	require.Len(t, before, 1)
	require.Equal(t, "127.0.0.1:1433/db1", before[0].instanceKey)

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
	assert.Equal(t, "127.0.0.2:1433/db2", after[0].instanceKey)
	assert.Empty(t, before[0].collectors)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 1)
	instance, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "127.0.0.2:1433/db2", instance)
}

func TestSqlServer_Clustering_NotifyClusterChange(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := clusteringTestMockDB(t, "system-a")
	dbB := clusteringTestMockDB(t, "system-b")
	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "database=db1") {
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
		return len(instances) == 1 && instances[0].instanceKey == "127.0.0.2:1433/db2"
	}, 5*time.Second, 10*time.Millisecond)

	cancel()
	select {
	case <-runDone:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not exit after context cancellation")
	}
}

func TestSqlServer_Clustering_UpdateRecomputesOwnership(t *testing.T) {
	clusterKeyDB3 := shard.StringKey("127.0.0.3:1433")
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false, clusterKeyDB3: true}}
	var gotExports cmp.Exports

	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "database=db3"):
			return clusteringTestMockDB(t, "system-c"), nil
		default:
			return clusteringTestMockDB(t, "system-a"), nil
		}
	})
	require.NoError(t, err)
	require.Len(t, c.loadInstances(), 1)

	// A config reload re-applies the ownership filter to the new database set.
	args := clusteringTestArgs()
	args.Databases = append(args.Databases, DatabaseArguments{Name: "db3", DataSourceName: "sqlserver://user:pass@127.0.0.3:1433?database=db3"})
	require.NoError(t, c.Update(args))

	instances := c.loadInstances()
	require.Len(t, instances, 2)
	assert.ElementsMatch(t,
		[]string{"127.0.0.1:1433/db1", "127.0.0.3:1433/db3"},
		[]string{instances[0].instanceKey, instances[1].instanceKey})
}

func TestSqlServer_Clustering_LookupErrorOwnsNothing(t *testing.T) {
	// A lookup only errors while no peer is eligible to own a key, as on a
	// node that hasn't joined as a participant yet. Failing open there would
	// make every node of a freshly started cluster connect to every database.
	fake := &fakeCluster{ready: true, err: assert.AnError}
	var gotExports cmp.Exports

	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, _ string) (*sql.DB, error) {
		t.Error("unexpected database connection while no peer is eligible to own databases")
		return nil, assert.AnError
	})
	require.NoError(t, err)

	assert.Empty(t, c.loadInstances())

	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeHealthy, h.Health)
	assert.Contains(t, h.Message, "no databases are currently owned")
}

func TestSqlServer_Clustering_ReconcilePicksUpDatabasesAfterLookupError(t *testing.T) {
	fake := &fakeCluster{ready: true, err: assert.AnError}
	var gotExports cmp.Exports

	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "database=db1"):
			return clusteringTestMockDB(t, "system-a"), nil
		default:
			return clusteringTestMockDB(t, "system-b"), nil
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
	assert.Equal(t, "127.0.0.1:1433/db1", instances[0].instanceKey)
}

func TestSqlServer_Clustering_ClusterServiceDisabledOwnsEverything(t *testing.T) {
	// With the cluster service disabled, the component's clustering block must
	// be ignored. Lookups error until the node has joined as a participant after
	// its initial load, and that must not leave every database unowned.
	fake := &fakeCluster{ready: true, disabled: true, err: assert.AnError}
	var gotExports cmp.Exports

	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "database=db1"):
			return clusteringTestMockDB(t, "system-a"), nil
		default:
			return clusteringTestMockDB(t, "system-b"), nil
		}
	})
	require.NoError(t, err)

	assert.Len(t, c.loadInstances(), 2)
}

func TestSqlServer_Clustering_SingleDatabaseStandby(t *testing.T) {
	// The single-DSN form participates in clustering too: a node that
	// doesn't own the database goes standby instead of collecting.
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{shard.StringKey("127.0.0.1:1433"): false}}
	var gotExports cmp.Exports

	args := Arguments{
		DataSourceName:        "sqlserver://user:pass@127.0.0.1:1433?database=db",
		QueryTimeout:          10 * time.Second,
		Clustering:            cluster.ComponentBlock{Enabled: true},
		DisableCollectors:     []string{"schema_details", "server_configuration", "server_metrics", "query_metrics", "query_samples", "query_details", "explain_plans"},
		QueryMetricsArguments: defaultArguments().QueryMetricsArguments,
	}

	c, err := newComponent(clusteringTestOptions(t, fake, &gotExports), args, func(_ string, _ string) (*sql.DB, error) {
		t.Error("unexpected database connection on a non-owning node")
		return nil, assert.AnError
	})
	require.NoError(t, err)

	assert.Empty(t, c.loadInstances())
	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeHealthy, h.Health)
	assert.Contains(t, h.Message, "no databases are currently owned")
}

func TestTaggedPinger_PingContext(t *testing.T) {
	for _, failure := range []bool{false, true} {
		name := "success"
		if failure {
			name = "query error"
		}
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual), sqlmock.MonitorPingsOption(true))
			require.NoError(t, err)
			defer db.Close()
			queryErr := errors.New("connection unavailable")
			// Expect tagged SQL, not a call to the driver's Ping method.
			expectation := mock.ExpectQuery(collector.PingQuery)
			if failure {
				expectation.WillReturnError(queryErr)
			} else {
				expectation.WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(1)).RowsWillBeClosed()
			}
			err = taggedPinger{db: db}.PingContext(context.Background())
			if failure {
				require.ErrorIs(t, err, queryErr)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestTaggedPinger_PingContextCanceled(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, taggedPinger{db: db}.PingContext(ctx), context.Canceled)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFormatDSN(t *testing.T) {
	tests := []struct {
		name            string
		dsn             string
		expectedDSN     string
		expectedAppName string
	}{
		{
			name:            "url form without query params",
			dsn:             "sqlserver://user:pass@products-db:1433",
			expectedDSN:     "sqlserver://user:pass@products-db:1433?app+name=grafana%3Aalloy%3Adatabase_observability",
			expectedAppName: collector.AppName,
		},
		{
			name:            "url form with existing query params",
			dsn:             "sqlserver://user:pass@products-db:1433?database=products&encrypt=true",
			expectedDSN:     "sqlserver://user:pass@products-db:1433?app+name=grafana%3Aalloy%3Adatabase_observability&database=products&encrypt=true",
			expectedAppName: collector.AppName,
		},
		{
			name:            "url form with empty app name replaces it",
			dsn:             "sqlserver://user:pass@products-db:1433?App+Name=&database=products",
			expectedDSN:     "sqlserver://user:pass@products-db:1433?app+name=grafana%3Aalloy%3Adatabase_observability&database=products",
			expectedAppName: collector.AppName,
		},
		{
			name:            "url form preserves custom app name",
			dsn:             "sqlserver://user:pass@products-db:1433?app+name=custom-app&database=products",
			expectedDSN:     "sqlserver://user:pass@products-db:1433?app+name=custom-app&database=products",
			expectedAppName: "custom-app",
		},
		{
			name:            "ado form without app name",
			dsn:             "server=products-db;port=1433;user id=user;password=pass;database=products",
			expectedDSN:     "server=products-db;port=1433;user id=user;password=pass;database=products;app name=grafana:alloy:database_observability",
			expectedAppName: collector.AppName,
		},
		{
			name:            "ado form with trailing semicolon",
			dsn:             "server=products-db;database=products;",
			expectedDSN:     "server=products-db;database=products;app name=grafana:alloy:database_observability",
			expectedAppName: collector.AppName,
		},
		{
			name:            "ado form preserves custom application name synonym",
			dsn:             "server=products-db;database=products;application name=custom-ado",
			expectedDSN:     "server=products-db;database=products;application name=custom-ado",
			expectedAppName: "custom-ado",
		},
		{
			name:            "ado form preserves custom app synonym",
			dsn:             "server=products-db;database=products;app=custom-short",
			expectedDSN:     "server=products-db;database=products;app=custom-short",
			expectedAppName: "custom-short",
		},
		{
			name:            "odbc form without app name",
			dsn:             "odbc:server=products-db;user id=user;password=pass;database=products",
			expectedDSN:     "odbc:server=products-db;user id=user;password=pass;database=products;app name=grafana:alloy:database_observability",
			expectedAppName: collector.AppName,
		},
		{
			name:            "odbc form preserves custom app name",
			dsn:             "odbc:server=products-db;database=products;app name=custom-odbc",
			expectedDSN:     "odbc:server=products-db;database=products;app name=custom-odbc",
			expectedAppName: "custom-odbc",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := formatDSN(tt.dsn)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedDSN, got)

			cfg, err := msdsn.Parse(got)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedAppName, cfg.AppName)
		})
	}

	t.Run("invalid dsn returns error", func(t *testing.T) {
		_, err := formatDSN("sqlserver://user:pass@products-db:not-a-port")
		require.Error(t, err)
	})
}
