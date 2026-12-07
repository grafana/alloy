package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/grafana/ckit/peer"
	"github.com/grafana/ckit/shard"
	"github.com/grafana/loki/pkg/push"
	pg_collector "github.com/prometheus-community/postgres_exporter/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	cmp "github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/component/database_observability/postgres/collector"
	"github.com/grafana/alloy/internal/component/discovery"
	exporter_postgres "github.com/grafana/alloy/internal/component/prometheus/exporter/postgres"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/service/cluster"
	http_service "github.com/grafana/alloy/internal/service/http"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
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

func newTestComponent(t *testing.T, openSQL func(string, string) (*sql.DB, error)) *Component {
	t.Helper()
	opts := cmp.Options{
		ID:            "test",
		Logger:        logging.NewSlogNop(),
		OnStateChange: func(e cmp.Exports) {},
		GetServiceData: func(name string) (any, error) {
			return http_service.Data{MemoryListenAddr: "127.0.0.1:0", BaseHTTPPath: "/"}, nil
		},
	}
	args := Arguments{
		DataSourceName:    alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
		ForwardTo:         []loki.LogsReceiver{},
		Targets:           []discovery.Target{},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "explain_plans"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}
	c := &Component{
		opts:          opts,
		args:          args,
		fanout:        loki.NewFanout(args.ForwardTo),
		handler:       loki.NewLogsReceiver(),
		openSQL:       openSQL,
		logsReceivers: map[string]*receiverPump{},
	}
	c.storeInstances([]*dbInstance{{
		cfg:         databaseConfig{dsn: args.DataSourceName},
		instanceKey: "test-instance",
		baseTarget: discovery.NewTargetFromMap(map[string]string{
			"instance": "test-instance",
			"job":      "database_observability",
		}),
		registry:     prometheus.NewRegistry(),
		healthErr:    atomic.NewString(""),
		logsReceiver: loki.NewLogsReceiver(),
	}})
	return c
}

// testServerInfoRows returns a selectServerInfo result set
func testServerInfoRows(systemID string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"system_identifier", "inet_server_addr", "inet_server_port", "version"}).
		AddRow(systemID, "127.0.0.1", "5432", "14.0")
}

func Test_defaultExclusions(t *testing.T) {
	exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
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
		"template0",
		"template1",
	}, args.ExcludeDatabases)

	assert.Equal(t, []string{
		"azuresu",
		"cloudsqladmin",
		"db-o11y",
		"rdsadmin",
	}, args.ExcludeUsers)

	assert.True(t, args.ExcludeCurrentUser, "exclude_current_user should default to true")
	assert.Nil(t, args.QuerySampleArguments.ExcludeCurrentUser, "query_samples.exclude_current_user should default to unset")
}

func Test_enableOrDisableCollectors(t *testing.T) {
	t.Run("nothing specified (default behavior)", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:  true,
			collector.QuerySamplesCollector:  true,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})

	t.Run("enable collectors", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		enable_collectors = ["query_details"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:  true,
			collector.QuerySamplesCollector:  true,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})

	t.Run("disable collectors", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		disable_collectors = ["query_details"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:  false,
			collector.QuerySamplesCollector:  true,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})

	t.Run("enable collectors takes precedence over disable collectors", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		disable_collectors = ["query_details"]
		enable_collectors = ["query_details"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:  true,
			collector.QuerySamplesCollector:  true,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})

	t.Run("unknown collectors are ignored", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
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
			collector.QueryDetailsCollector:  true,
			collector.QuerySamplesCollector:  true,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})

	t.Run("enable query_samples collector", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		enable_collectors = ["query_samples"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:  true,
			collector.QuerySamplesCollector:  true,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})

	t.Run("enable schema_details collector", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		enable_collectors = ["schema_details"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:  true,
			collector.QuerySamplesCollector:  true,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})

	t.Run("enable multiple collectors", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		enable_collectors = ["query_details", "query_samples"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:  true,
			collector.QuerySamplesCollector:  true,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})

	t.Run("disable query_samples collector", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		disable_collectors = ["query_samples"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)

		actualCollectors := enableOrDisableCollectors(args)

		assert.Equal(t, map[string]bool{
			collector.QueryDetailsCollector:  true,
			collector.QuerySamplesCollector:  false,
			collector.SchemaDetailsCollector: true,
			collector.ExplainPlanCollector:   true,
			collector.TableStatsCollector:    false,
			collector.IndexStatsCollector:    false,
		}, actualCollectors)
	})
}

func TestQueryRedactionConfig(t *testing.T) {
	t.Run("default behavior - query redaction enabled", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		enable_collectors = ["query_samples"]
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)
		assert.False(t, args.QuerySampleArguments.DisableQueryRedaction, "query redaction should be enabled by default")
	})

	t.Run("explicitly disable query redaction", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		enable_collectors = ["query_samples"]
		query_samples {
			disable_query_redaction = true
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)
		assert.True(t, args.QuerySampleArguments.DisableQueryRedaction, "query redaction should be disabled when explicitly set")
	})

	t.Run("explicitly enable query redaction", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		enable_collectors = ["query_samples"]
		query_samples {
			disable_query_redaction = false
		}
	`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)
		assert.False(t, args.QuerySampleArguments.DisableQueryRedaction, "query redaction should be enabled when explicitly set to false")
	})
}

func TestQuerySamples_ExcludeCurrentUser_ConfigParsing(t *testing.T) {
	t.Run("unset by default", func(t *testing.T) {
		cfg := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		assert.Nil(t, args.QuerySampleArguments.ExcludeCurrentUser, "should default to nil (unset)")
	})

	t.Run("explicitly true", func(t *testing.T) {
		cfg := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		query_samples {
			exclude_current_user = true
		}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NotNil(t, args.QuerySampleArguments.ExcludeCurrentUser)
		assert.True(t, *args.QuerySampleArguments.ExcludeCurrentUser)
	})

	t.Run("explicitly false", func(t *testing.T) {
		cfg := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		query_samples {
			exclude_current_user = false
		}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NotNil(t, args.QuerySampleArguments.ExcludeCurrentUser)
		assert.False(t, *args.QuerySampleArguments.ExcludeCurrentUser)
	})
}

func TestQuerySamples_EnablePreClassifiedWaitEvents_ConfigParsing(t *testing.T) {
	t.Run("enabled by default", func(t *testing.T) {
		cfg := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		assert.True(t, args.QuerySampleArguments.EnablePreClassifiedWaitEvents)
	})

	t.Run("explicitly false", func(t *testing.T) {
		cfg := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		query_samples {
			enable_pre_classified_wait_events = false
		}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		assert.False(t, args.QuerySampleArguments.EnablePreClassifiedWaitEvents)
	})
}

func TestPostgres_ExcludeCurrentUser_Runtime(t *testing.T) {
	t.Run("when true, queries current_user and merges it into effective exclude list", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true), sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		mock.ExpectPing()
		mock.ExpectQuery(selectServerInfo).
			WillReturnRows(testServerInfoRows("1234567890"))
		mock.ExpectQuery(`SELECT current_user`).
			WillReturnRows(sqlmock.NewRows([]string{"current_user"}).AddRow("alloy_monitor"))

		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) { return db, nil })
		c.args.ExcludeCurrentUser = true
		c.args.ExcludeUsers = []string{"rdsadmin"}

		require.NoError(t, c.connectAndStartCollectors(context.Background(), c.loadInstances()[0]))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("when false, current_user is not queried", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true), sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		mock.ExpectPing()
		mock.ExpectQuery(selectServerInfo).
			WillReturnRows(testServerInfoRows("1234567890"))

		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) { return db, nil })
		c.args.ExcludeCurrentUser = false

		require.NoError(t, c.connectAndStartCollectors(context.Background(), c.loadInstances()[0]))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns wrapped error when current_user query fails", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true), sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		mock.ExpectPing()
		mock.ExpectQuery(selectServerInfo).
			WillReturnRows(testServerInfoRows("1234567890"))
		mock.ExpectQuery(`SELECT current_user`).WillReturnError(assert.AnError)

		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) { return db, nil })
		c.args.ExcludeCurrentUser = true

		err = c.connectAndStartCollectors(context.Background(), c.loadInstances()[0])
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to query current_user")
	})
}

func TestPostgres_ServerID(t *testing.T) {
	// A read replica is a physical copy of its primary, so the two always
	// report the same system identifier, and where the server address is
	// unavailable or shared they report the same address and port too.
	const sharedSystemID = "7693168143673385005"

	// serverIDFor connects one server reached at endpoint and returns the
	// server_id the component derived for it.
	serverIDFor := func(t *testing.T, endpoint string) string {
		t.Helper()

		db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true), sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		mock.ExpectPing()
		mock.ExpectQuery(selectServerInfo).WillReturnRows(testServerInfoRows(sharedSystemID))

		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) { return db, nil })
		inst := c.loadInstances()[0]
		inst.instanceKey = endpoint

		require.NoError(t, c.connectAndStartCollectors(context.Background(), inst))
		require.NoError(t, mock.ExpectationsWereMet())
		require.NotEmpty(t, inst.exportedTargets)

		serverID, ok := inst.exportedTargets[0].Get("server_id")
		require.True(t, ok, "exported target carries no server_id label")
		return serverID
	}

	const primaryEndpoint = "postgresql://db.abc.us-east-1.rds.amazonaws.com:5432/app"
	primary := serverIDFor(t, primaryEndpoint)
	replica1 := serverIDFor(t, "postgresql://db-replica-1.abc.us-east-1.rds.amazonaws.com:5432/app")
	replica2 := serverIDFor(t, "postgresql://db-replica-2.abc.us-east-1.rds.amazonaws.com:5432/app")

	assert.NotEqual(t, primary, replica1, "a primary and its replica share a server_id")
	assert.NotEqual(t, replica1, replica2, "two read replicas of one primary share a server_id")

	// The same server keeps its server_id across reconnects.
	assert.Equal(t, primary, serverIDFor(t, primaryEndpoint))
}

func TestQuerySamples_ExcludeCurrentUser_LocalPrecedence(t *testing.T) {
	ptrBool := func(b bool) *bool { return &b }

	currentUserRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"current_user"}).AddRow("alloy_monitor")
	}
	emptyActivityRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{
			"now", "datname", "pid", "leader_pid",
			"usename", "application_name", "client_addr", "client_port",
			"backend_type", "backend_start", "backend_xid", "backend_xmin",
			"xact_start", "state", "state_change", "wait_event_type",
			"wait_event", "blocked_by_pids", "query_start", "query_id",
		})
	}

	setup := func(t *testing.T) (*Component, sqlmock.Sqlmock, *sql.DB) {
		t.Helper()
		db, mock, err := sqlmock.New(
			sqlmock.MonitorPingsOption(true),
			sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp),
		)
		require.NoError(t, err)
		mock.MatchExpectationsInOrder(false)

		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) { return db, nil })
		c.args.EnableCollectors = []string{"query_samples"}
		c.args.DisableCollectors = []string{"query_details", "schema_details", "explain_plans"}
		// Avoid scraping more than once during the test.
		c.args.QuerySampleArguments.CollectInterval = time.Hour
		return c, mock, db
	}

	expectPrelude := func(mock sqlmock.Sqlmock, mockSelectCurrentUser bool) {
		mock.ExpectPing()
		mock.ExpectQuery(regexp.QuoteMeta(selectServerInfo)).WillReturnRows(testServerInfoRows("1234567890"))
		if mockSelectCurrentUser {
			mock.ExpectQuery(regexp.QuoteMeta("SELECT current_user")).WillReturnRows(currentUserRows())
		}
	}

	// regexes for the query_samples collector to verify users clause
	const (
		regexNoCurrentUser   = `AND d\.datname NOT IN \('azure_maintenance', 'alloydbadmin', 'alloydbmetadata', 'azure_sys', 'cloudsqladmin', 'rdsadmin', 'template0', 'template1'\)\s*AND s\.usename NOT IN \(%s\)\s*\z`
		regexWithCurrentUser = `AND d\.datname NOT IN \('azure_maintenance', 'alloydbadmin', 'alloydbmetadata', 'azure_sys', 'cloudsqladmin', 'rdsadmin', 'template0', 'template1'\)\s*AND s\.usesysid != \(select oid from pg_roles where rolname = current_user\)\s*AND s\.usename NOT IN \(%s\)\s*\z`
	)

	t.Run("local override unset inherits top-level cascade", func(t *testing.T) {
		c, mock, db := setup(t)
		defer db.Close()
		c.args.ExcludeCurrentUser = true
		c.args.ExcludeUsers = []string{"custom_user"}
		c.args.QuerySampleArguments.ExcludeCurrentUser = nil

		expectPrelude(mock, true)
		// effectiveExcludeUsers = defaultExcludedUsers + ['custom_user', 'alloy_monitor'], no current_user clause.
		mock.ExpectQuery(`(?s)` + fmt.Sprintf(regexNoCurrentUser, `'azuresu', 'cloudsqladmin', 'db-o11y', 'rdsadmin', 'custom_user', 'alloy_monitor'`)).
			WillReturnRows(emptyActivityRows())

		require.NoError(t, c.connectAndStartCollectors(context.Background(), c.loadInstances()[0]))
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 50*time.Millisecond)
	})

	t.Run("local override true forces deprecated SQL-side path", func(t *testing.T) {
		c, mock, db := setup(t)
		defer db.Close()
		c.args.ExcludeCurrentUser = true
		c.args.ExcludeUsers = []string{"custom_user"}
		c.args.QuerySampleArguments.ExcludeCurrentUser = ptrBool(true)

		expectPrelude(mock, true)
		// SQL contains the current_user clause, and uses defaultExcludedUsers + c.args.ExcludeUsers
		mock.ExpectQuery(`(?s)` + fmt.Sprintf(regexWithCurrentUser, `'azuresu', 'cloudsqladmin', 'db-o11y', 'rdsadmin', 'custom_user'`)).
			WillReturnRows(emptyActivityRows())

		require.NoError(t, c.connectAndStartCollectors(context.Background(), c.loadInstances()[0]))
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 50*time.Millisecond)
	})

	t.Run("local override false opts out and bypasses cascade", func(t *testing.T) {
		c, mock, db := setup(t)
		defer db.Close()
		c.args.ExcludeCurrentUser = true
		c.args.ExcludeUsers = []string{"custom_user"}
		c.args.QuerySampleArguments.ExcludeCurrentUser = ptrBool(false)

		expectPrelude(mock, true)
		// No current_user clause, uses defaultExcludedUsers + c.args.ExcludeUsers (no alloy_monitor appended).
		mock.ExpectQuery(`(?s)` + fmt.Sprintf(regexNoCurrentUser, `'azuresu', 'cloudsqladmin', 'db-o11y', 'rdsadmin', 'custom_user'`)).
			WillReturnRows(emptyActivityRows())

		require.NoError(t, c.connectAndStartCollectors(context.Background(), c.loadInstances()[0]))
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 50*time.Millisecond)
	})

	t.Run("top-level false with local override true engages SQL clause without lookup", func(t *testing.T) {
		c, mock, db := setup(t)
		defer db.Close()
		c.args.ExcludeCurrentUser = false
		c.args.ExcludeUsers = []string{"custom_user"}
		c.args.QuerySampleArguments.ExcludeCurrentUser = ptrBool(true)

		// Top-level is false, so SELECT current_user is NOT issued.
		expectPrelude(mock, false)
		// SQL still contains the current_user clause via the local override.
		mock.ExpectQuery(`(?s)` + fmt.Sprintf(regexWithCurrentUser, `'azuresu', 'cloudsqladmin', 'db-o11y', 'rdsadmin', 'custom_user'`)).
			WillReturnRows(emptyActivityRows())

		require.NoError(t, c.connectAndStartCollectors(context.Background(), c.loadInstances()[0]))
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 50*time.Millisecond)
	})

	t.Run("top-level false with local override unset is a no-op baseline", func(t *testing.T) {
		c, mock, db := setup(t)
		defer db.Close()
		c.args.ExcludeCurrentUser = false
		c.args.ExcludeUsers = []string{"custom_user"}
		c.args.QuerySampleArguments.ExcludeCurrentUser = nil

		// Top-level is false, so SELECT current_user is NOT issued.
		expectPrelude(mock, false)
		// Neither knob is on: no current_user clause, defaultExcludedUsers + c.args.ExcludeUsers.
		mock.ExpectQuery(`(?s)` + fmt.Sprintf(regexNoCurrentUser, `'azuresu', 'cloudsqladmin', 'db-o11y', 'rdsadmin', 'custom_user'`)).
			WillReturnRows(emptyActivityRows())

		require.NoError(t, c.connectAndStartCollectors(context.Background(), c.loadInstances()[0]))
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 50*time.Millisecond)
	})

	t.Run("top-level false with local override false renders identically to baseline", func(t *testing.T) {
		c, mock, db := setup(t)
		defer db.Close()
		c.args.ExcludeCurrentUser = false
		c.args.ExcludeUsers = []string{"custom_user"}
		c.args.QuerySampleArguments.ExcludeCurrentUser = ptrBool(false)

		// Top-level is false, so SELECT current_user is NOT issued.
		expectPrelude(mock, false)
		// Same observable SQL as the local=nil baseline above; the deprecated
		// branch is taken (warning logged) but the rendered query is unchanged.
		mock.ExpectQuery(`(?s)` + fmt.Sprintf(regexNoCurrentUser, `'azuresu', 'cloudsqladmin', 'db-o11y', 'rdsadmin', 'custom_user'`)).
			WillReturnRows(emptyActivityRows())

		require.NoError(t, c.connectAndStartCollectors(context.Background(), c.loadInstances()[0]))
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 50*time.Millisecond)
	})
}

func TestCollectionIntervals(t *testing.T) {
	t.Run("default intervals", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)
		assert.Equal(t, defaultArguments().QuerySampleArguments.CollectInterval, args.QuerySampleArguments.CollectInterval, "collect_interval for query_samples should default to 15 seconds")
	})

	t.Run("custom intervals", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		query_samples {
			collect_interval = "5s"
		}
		`

		var args Arguments
		err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
		require.NoError(t, err)
		assert.Equal(t, 5*time.Second, args.QuerySampleArguments.CollectInterval, "collect_interval for query_samples should be set to 5 seconds")
	})
}

func Test_addLokiLabels(t *testing.T) {
	t.Run("add required labels to loki entries", func(t *testing.T) {
		handler := loki.NewCollectingHandler()
		defer handler.Stop()
		entryHandler := addLokiLabels(handler, "some-instance-key", "some-system-id", nil)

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
			"server_id": model.LabelValue("some-system-id"),
			"engine":    model.LabelValue(collector.EngineName),
		}, handler.Received()[0].Labels)
		assert.Equal(t, "some-message", handler.Received()[0].Line)
	})

	t.Run("per-database rules run after the required labels", func(t *testing.T) {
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

func TestPostgres_Update_DBUnavailable_ReportsUnhealthy(t *testing.T) {
	args := Arguments{DataSourceName: "postgres://127.0.0.1:1/db?sslmode=disable"}
	opts := cmp.Options{
		ID:             "test.postgres",
		Logger:         logging.NewSlogNop(),
		OnStateChange:  func(e cmp.Exports) {},
		GetServiceData: testGetServiceData,
	}
	c, err := New(opts, args)
	require.NoError(t, err)

	h := c.CurrentHealth()
	assert.Equal(t, cmp.HealthTypeUnhealthy, h.Health)
	assert.NotEmpty(t, h.Message)
}

// runWithTimeout waits for wg, failing the test if it doesn't finish within
// 5 seconds. sync.WaitGroup has no channel of its own to select on, so this
// wraps it in one.
func runWithTimeout(t *testing.T, wg *sync.WaitGroup, timeoutMsg string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal(timeoutMsg)
	}
}

// TestPostgres_Update_RemovesStalePumps guards against a goroutine leak: a
// renamed or removed database_instance block must stop and drop its receiver
// pump, not just stop exporting it. See ensurePumps/removeStalePumps.
func TestPostgres_Update_RemovesStalePumps(t *testing.T) {
	opts := cmp.Options{
		ID:             "test.postgres",
		Logger:         logging.NewSlogNop(),
		OnStateChange:  func(e cmp.Exports) {},
		GetServiceData: testGetServiceData,
	}

	args := Arguments{
		Databases: []DatabaseArguments{
			{Name: "db1", DataSourceName: "postgres://127.0.0.1:1/db?sslmode=disable"},
		},
	}
	c, err := New(opts, args)
	require.NoError(t, err)

	c.mut.RLock()
	pump, ok := c.logsReceivers["db1"]
	c.mut.RUnlock()
	require.True(t, ok, "pump for db1 should exist after the initial Update")

	// Rename the block: db1 -> db2.
	renamed := Arguments{
		Databases: []DatabaseArguments{
			{Name: "db2", DataSourceName: "postgres://127.0.0.1:1/db?sslmode=disable"},
		},
	}
	require.NoError(t, c.Update(renamed))

	c.mut.RLock()
	_, staleStillTracked := c.logsReceivers["db1"]
	_, hasNew := c.logsReceivers["db2"]
	c.mut.RUnlock()
	assert.False(t, staleStillTracked, "db1's pump should be removed once its database_instance block is renamed away")
	assert.True(t, hasNew, "db2 should get its own pump")

	// pump.stop is closed synchronously by removeStalePumps inside Update, so
	// checking it would only prove the signal was sent, not that the pump's
	// goroutine actually received it and returned. Wait on pump.wg instead:
	// it's only Done once run() itself returns.
	runWithTimeout(t, &pump.wg, "db1's orphaned pump was never stopped: its goroutine leaks")
}

// TestPostgres_StopPumps_StopsLivePumps guards the final-teardown path:
// stopPumps must stop and join every pump still tracked in c.logsReceivers,
// not just the ones removeStalePumps already removed during Updates.
func TestPostgres_StopPumps_StopsLivePumps(t *testing.T) {
	opts := cmp.Options{
		ID:             "test.postgres",
		Logger:         logging.NewSlogNop(),
		OnStateChange:  func(e cmp.Exports) {},
		GetServiceData: testGetServiceData,
	}
	args := Arguments{
		Databases: []DatabaseArguments{
			{Name: "db1", DataSourceName: "postgres://127.0.0.1:1/db?sslmode=disable"},
		},
	}
	c, err := New(opts, args)
	require.NoError(t, err)

	c.mut.RLock()
	pump, ok := c.logsReceivers["db1"]
	c.mut.RUnlock()
	require.True(t, ok, "pump for db1 should exist after the initial Update")

	stopPumpsReturned := make(chan struct{})
	go func() {
		c.stopPumps()
		close(stopPumpsReturned)
	}()

	select {
	case <-stopPumpsReturned:
		// Expected: stopPumps closed db1's pump and waited for it to exit.
	case <-time.After(5 * time.Second):
		t.Fatal("stopPumps never returned: it isn't stopping/joining a live pump")
	}

	// Independently confirm db1's pump goroutine itself is done, rather than
	// only trusting that stopPumps returned: a version that silently skipped
	// this pump (e.g. built the wrong slice to wait on) would still return
	// without hanging.
	runWithTimeout(t, &pump.wg, "stopPumps returned without db1's pump goroutine having exited")
}

func TestPostgres_schema_details_collect_interval_is_parsed_from_config(t *testing.T) {
	exampleDBO11yAlloyConfig := `
	data_source_name = "postgres://db"
	forward_to = []
	targets = []
	schema_details {
		collect_interval = "11s"
	}
`

	var args Arguments
	err := syntax.Unmarshal([]byte(exampleDBO11yAlloyConfig), &args)
	require.NoError(t, err)

	assert.Equal(t, 11*time.Second, args.SchemaDetailsArguments.CollectInterval)
}

func Test_parseCloudProvider(t *testing.T) {
	t.Run("parse aws cloud provider block", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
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
		data_source_name = "postgres://db"
		forward_to = []
		targets = []
		cloud_provider {
			azure {
				subscription_id = "sub-12345-abcde"
				resource_group  = "my-resource-group"
				server_name     = "my-postgres-server"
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
		assert.Equal(t, "my-postgres-server", args.CloudProvider.Azure.ServerName)
	})

	t.Run("parse azure cloud provider block without optional server_name", func(t *testing.T) {
		exampleDBO11yAlloyConfig := `
		data_source_name = "postgres://db"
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
		data_source_name = "postgres://db"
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
		data_source_name = "postgres://db"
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
		data_source_name = "postgres://db"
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

func Test_LogsReceiver_ExportedImmediately(t *testing.T) {
	var exports Exports
	opts := cmp.Options{
		ID:         "test",
		Logger:     logging.NewSlogNop(),
		Registerer: nil,
		OnStateChange: func(e cmp.Exports) {
			exports = e.(Exports)
		},
		GetServiceData: testGetServiceData,
	}

	args := Arguments{
		DataSourceName: alloytypes.Secret("postgres://user:pass@localhost:5432/testdb"),
		ForwardTo:      []loki.LogsReceiver{},
		Targets:        []discovery.Target{},
	}

	c, err := New(opts, args)
	require.NoError(t, err)

	require.NotNil(t, exports.LogsReceiver, "LogsReceiver should be exported immediately")
	require.NotNil(t, c.logsReceivers[""], "component should have a receiver pump for the single-DSN form")
	assert.Equal(t, c.logsReceivers[""].exported, exports.LogsReceiver)
	assert.Empty(t, exports.LogsReceivers, "logs_receivers should be empty in the single-DSN form")
}

func Test_connectAndStartCollectors(t *testing.T) {
	t.Run("returns error when database connection fails", func(t *testing.T) {
		opts := cmp.Options{
			ID:             "test-component",
			Logger:         logging.NewSlogNop(),
			Registerer:     nil,
			OnStateChange:  func(e cmp.Exports) {},
			GetServiceData: testGetServiceData,
		}

		args := Arguments{
			DataSourceName: alloytypes.Secret("postgres://user:pass@127.0.0.1:1/unreachable?sslmode=disable&connect_timeout=1"),
			ForwardTo:      []loki.LogsReceiver{},
			Targets:        []discovery.Target{},
		}

		c, err := New(opts, args)
		require.NoError(t, err)

		// Verify that connectAndStartCollectors returns an error
		err = c.connectAndStartCollectors(context.Background(), c.loadInstances()[0])
		assert.Error(t, err, "should return error when connection fails")
		assert.Contains(t, err.Error(), "failed to", "error should indicate connection failure")
	})

	t.Run("closes existing connection before reconnecting", func(t *testing.T) {
		// This test verifies that connectAndStartCollectors properly closes
		// an existing connection before attempting a new one
		opts := cmp.Options{
			ID:             "test-component",
			Logger:         logging.NewSlogNop(),
			Registerer:     nil,
			OnStateChange:  func(e cmp.Exports) {},
			GetServiceData: testGetServiceData,
		}

		args := Arguments{
			DataSourceName: alloytypes.Secret("postgres://user:pass@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"),
			ForwardTo:      []loki.LogsReceiver{},
			Targets:        []discovery.Target{},
		}

		c, err := New(opts, args)
		require.NoError(t, err)

		// The component should handle nil dbConnection gracefully
		assert.Nil(t, c.loadInstances()[0].dbConnection, "dbConnection should be nil initially after failed connection")

		// Calling connectAndStartCollectors again should not panic
		err = c.connectAndStartCollectors(context.Background(), c.loadInstances()[0])
		assert.Error(t, err, "should return error for unreachable database")
	})
}

type fakeClosableCollector struct {
	prometheus.Collector
	closeCalls int
}

func newFakeClosableCollector(name string) *fakeClosableCollector {
	gauge := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: name,
		Help: name,
	})
	return &fakeClosableCollector{Collector: gauge}
}

func (c *fakeClosableCollector) CloseServers() {
	c.closeCalls++
}

func TestComponent_cleanupExporterCollectors(t *testing.T) {
	t.Run("closes closable exporters and unregisters them", func(t *testing.T) {
		registry := prometheus.NewRegistry()
		collector := newFakeClosableCollector("test_cleanup_exporter_collectors_closable")
		require.NoError(t, registry.Register(collector))

		inst := &dbInstance{
			registry:           registry,
			exporterCollectors: []prometheus.Collector{collector},
		}

		inst.cleanupExporterCollectors()

		assert.Equal(t, 1, collector.closeCalls)
		assert.Nil(t, inst.exporterCollectors)
		assert.False(t, registry.Unregister(collector))
	})

	t.Run("unregisters non-closable collectors without panicking", func(t *testing.T) {
		registry := prometheus.NewRegistry()
		collector := prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "test_cleanup_exporter_collectors_plain",
			Help: "test",
		})
		collector.Set(1)
		require.NoError(t, registry.Register(collector))

		inst := &dbInstance{
			registry:           registry,
			exporterCollectors: []prometheus.Collector{collector},
		}

		inst.cleanupExporterCollectors()

		assert.Nil(t, inst.exporterCollectors)
		assert.False(t, registry.Unregister(collector))
	})
}

func TestPostgres_Reconnection(t *testing.T) {
	t.Run("tryReconnect fails and maintains health error", func(t *testing.T) {
		opts := cmp.Options{
			ID:             "test",
			Logger:         logging.NewSlogNop(),
			OnStateChange:  func(e cmp.Exports) {},
			GetServiceData: testGetServiceData,
		}

		args := Arguments{
			DataSourceName: alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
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
		// First mock: will fail
		db1, mock1, err := sqlmock.New(sqlmock.MonitorPingsOption(true), sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db1.Close()

		mock1.ExpectPing().WillReturnError(assert.AnError)

		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) { return db1, nil })

		// First attempt: connection fails
		err = c.tryReconnect(context.Background())
		assert.Error(t, err)
		assert.NotEmpty(t, c.loadInstances()[0].healthErr.Load())

		// Second mock: will succeed
		db2, mock2, err := sqlmock.New(sqlmock.MonitorPingsOption(true), sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db2.Close()
		mock2.ExpectPing()
		mock2.ExpectQuery(selectServerInfo).
			WillReturnRows(testServerInfoRows("1234567890"))
		c.openSQL = func(_ string, _ string) (*sql.DB, error) { return db2, nil }

		// Second attempt: connection succeeds and clears error
		err = c.tryReconnect(context.Background())
		assert.NoError(t, err)
		assert.Empty(t, c.loadInstances()[0].healthErr.Load())
	})

	t.Run("Run exits on context cancellation", func(t *testing.T) {
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) { return nil, assert.AnError })
		inst := c.loadInstances()[0]
		oldCollector := newFakeClosableCollector("test_run_cleanup_old_exporter")
		require.NoError(t, inst.registry.Register(oldCollector))
		inst.exporterCollectors = []prometheus.Collector{oldCollector}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := c.Run(ctx)
		assert.NoError(t, err)

		assert.Equal(t, 1, oldCollector.closeCalls)
		assert.Nil(t, inst.exporterCollectors)
		assert.False(t, inst.registry.Unregister(oldCollector))
	})
}

func Test_PrometheusExporterBlock(t *testing.T) {
	t.Run("absent when not specified", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)
		assert.Nil(t, args.PrometheusExporter)
	})

	t.Run("present with defaults when empty block", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			prometheus_exporter {}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)
		require.NotNil(t, args.PrometheusExporter)
		exporterArgs := exporter_postgres.Arguments(*args.PrometheusExporter)
		assert.False(t, exporterArgs.DisableDefaultMetrics)
		assert.False(t, exporterArgs.DisableSettingsMetrics)
	})

	t.Run("present with explicit config", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			prometheus_exporter {
				disable_settings_metrics = true
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)
		require.NotNil(t, args.PrometheusExporter)
		exporterArgs := exporter_postgres.Arguments(*args.PrometheusExporter)
		assert.True(t, exporterArgs.DisableSettingsMetrics)
	})

	t.Run("error when both prometheus_exporter and targets are set", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			targets = [{"__address__" = "localhost:9187"}]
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
				data_source_name = "postgres://user:pass@localhost:5432/orders"
				cloud_provider {
					aws {
						arn = "arn:aws:rds:us-east-1:123456789012:db:orders"
					}
				}
			}
			database_instance "billing" {
				data_source_name = "postgres://user:pass@localhost:5432/billing"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.NoError(t, err)

		require.Len(t, args.Databases, 2)
		assert.Equal(t, "orders", args.Databases[0].Name)
		assert.Equal(t, alloytypes.Secret("postgres://user:pass@localhost:5432/orders"), args.Databases[0].DataSourceName)
		require.NotNil(t, args.Databases[0].CloudProvider)
		assert.Equal(t, "arn:aws:rds:us-east-1:123456789012:db:orders", args.Databases[0].CloudProvider.AWS.ARN)
		assert.Equal(t, "billing", args.Databases[1].Name)
	})

	t.Run("data_source_name and database_instance blocks are mutually exclusive", func(t *testing.T) {
		cfg := `
			data_source_name = "postgres://user:pass@localhost:5432/db"
			forward_to = []
			database_instance "orders" {
				data_source_name = "postgres://user:pass@localhost:5432/orders"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, "data_source_name and database_instance blocks are mutually exclusive")
	})

	t.Run("targets and database_instance blocks are mutually exclusive", func(t *testing.T) {
		cfg := `
			forward_to = []
			targets = [{"__address__" = "localhost:9187"}]
			database_instance "orders" {
				data_source_name = "postgres://user:pass@localhost:5432/orders"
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
				data_source_name = "postgres://user:pass@localhost:5432/orders"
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
				data_source_name = "postgres://user:pass@localhost:5432/orders"
			}
			database_instance "orders" {
				data_source_name = "postgres://user:pass@localhost:5432/billing"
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
				{Name: "bad name", DataSourceName: "postgres://user:pass@localhost:5432/orders"},
			},
		}
		err := args.Validate()
		require.ErrorContains(t, err, "must be a valid identifier")
	})

	t.Run("database blocks resolving to the same server", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "postgres://user:pass@localhost:5432/orders"
			}
			database_instance "orders_replica" {
				data_source_name = "postgres://other:pass@localhost:5432/orders"
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.EqualError(t, err, `database_instance blocks "orders" and "orders_replica" resolve to the same server`)
	})

	t.Run("targets is not a valid attribute of database_instance blocks", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "postgres://user:pass@localhost:5432/orders"
				targets = [{"__address__" = "localhost:9187"}]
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
				data_source_name = "postgres://user:pass@localhost:5432/orders"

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
				data_source_name = "postgres://user:pass@localhost:5432/billing"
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
				data_source_name = "postgres://user:pass@localhost:5432/orders"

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
				data_source_name = "postgres://user:pass@localhost:5432/orders"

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

	t.Run("a labeldrop rule must not remove a reserved label", func(t *testing.T) {
		cfg := `
			forward_to = []
			database_instance "orders" {
				data_source_name = "postgres://user:pass@localhost:5432/orders"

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

func multiDatabaseTestMockDB(t *testing.T, systemID string) *sql.DB {
	t.Helper()

	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	mock.MatchExpectationsInOrder(false)
	mock.ExpectPing()
	mock.ExpectPing()
	mock.ExpectQuery(regexp.QuoteMeta(selectServerInfo)).
		WillReturnRows(testServerInfoRows(systemID))
	return db
}

func multiDatabaseTestArgs() Arguments {
	return Arguments{
		Databases: []DatabaseArguments{
			{Name: "a", DataSourceName: "postgres://user:pass@127.0.0.1:5432/db1?sslmode=disable"},
			{Name: "b", DataSourceName: "postgres://user:pass@127.0.0.1:5432/db2?sslmode=disable"},
		},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "explain_plans"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}
}

func TestPostgres_MultipleDatabases(t *testing.T) {
	args := multiDatabaseTestArgs()

	var gotExports cmp.Exports
	opts := cmp.Options{
		ID:             "test.postgres",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) { gotExports = e },
	}

	dbA := multiDatabaseTestMockDB(t, "system-a")
	dbB := multiDatabaseTestMockDB(t, "system-b")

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
	assert.Equal(t, "postgresql://127.0.0.1:5432/db1", instanceA)
	pathA, _ := exported.Targets[0].Get(model.MetricsPathLabel)
	assert.True(t, strings.HasSuffix(pathA, "/db/a/metrics"), "unexpected metrics path %q", pathA)

	instanceB, _ := exported.Targets[1].Get("instance")
	assert.Equal(t, "postgresql://127.0.0.1:5432/db2", instanceB)
	pathB, _ := exported.Targets[1].Get(model.MetricsPathLabel)
	assert.True(t, strings.HasSuffix(pathB, "/db/b/metrics"), "unexpected metrics path %q", pathB)

	// Each database gets its own exported logs receiver; the legacy
	// single-DSN logs_receiver is not exported.
	assert.Nil(t, exported.LogsReceiver)
	require.Len(t, exported.LogsReceivers, 2)
	require.Contains(t, exported.LogsReceivers, "a")
	require.Contains(t, exported.LogsReceivers, "b")
	assert.NotEqual(t, exported.LogsReceivers["a"], exported.LogsReceivers["b"])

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

// TestPostgres_PerDatabaseRules_Targets checks that the rules of a
// database_instance block are applied to that database's exported target only,
// and that they run after the component's own relabeling rules.
func TestPostgres_PerDatabaseRules_Targets(t *testing.T) {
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

	args := multiDatabaseTestArgs()
	args.Databases[0].Rules = []*relabel.Config{&envRule, &shortIDRule}
	args.Databases[1].Rules = []*relabel.Config{&stagingRule}
	require.NoError(t, args.Validate())

	var gotExports cmp.Exports
	opts := cmp.Options{
		ID:             "test.postgres",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) { gotExports = e },
	}

	dbA := multiDatabaseTestMockDB(t, "system-a")
	dbB := multiDatabaseTestMockDB(t, "system-b")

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

func TestPostgres_MultipleDatabases_PartialFailure(t *testing.T) {
	args := multiDatabaseTestArgs()

	var gotExports cmp.Exports
	opts := cmp.Options{
		ID:             "test.postgres",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) { gotExports = e },
	}

	dbA := multiDatabaseTestMockDB(t, "system-a")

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

	// Only the connected database exports targets, but both databases export
	// their logs receiver: the receiver of an unreachable database accepts
	// (and discards) entries instead of blocking its upstream components.
	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 1)
	instance, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "postgresql://127.0.0.1:5432/db1", instance)

	require.Len(t, exported.LogsReceivers, 2)
	require.Contains(t, exported.LogsReceivers, "b")
}

// TestPostgres_Update_FailedRebuildKeepsOldInstances tests that when Update
// can't build the new instances, it returns an error and the previous
// instances keep running untouched.
func TestPostgres_Update_FailedRebuildKeepsOldInstances(t *testing.T) {
	failGetServiceData := false
	opts := cmp.Options{
		ID:     "test.postgres",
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
		DataSourceName:    "postgres://user:pass@127.0.0.1:5432/db?sslmode=disable",
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "explain_plans"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}

	db := multiDatabaseTestMockDB(t, "system-1")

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

// TestPostgres_ExportedReceiversStableAcrossUpdates tests that an Update
// doesn't replace the exported logs receivers, so downstream components keep
// a valid reference across config reloads.
func TestPostgres_ExportedReceiversStableAcrossUpdates(t *testing.T) {
	args := Arguments{
		Databases: []DatabaseArguments{
			{Name: "a", DataSourceName: "postgres://user:pass@127.0.0.1:5432/db1?sslmode=disable"},
		},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "explain_plans"},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}

	var gotExports cmp.Exports
	opts := cmp.Options{
		ID:             "test.postgres",
		Logger:         logging.NewSlogNop(),
		GetServiceData: testGetServiceData,
		OnStateChange:  func(e cmp.Exports) { gotExports = e },
	}

	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	mock.MatchExpectationsInOrder(false)
	for range 2 {
		mock.ExpectPing()
		mock.ExpectQuery(regexp.QuoteMeta(selectServerInfo)).
			WillReturnRows(testServerInfoRows("system-1"))
	}

	c, err := new(opts, args, func(_ string, _ string) (*sql.DB, error) { return db, nil })
	require.NoError(t, err)

	first, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Contains(t, first.LogsReceivers, "a")

	require.NoError(t, c.Update(args))

	second, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Contains(t, second.LogsReceivers, "a")
	assert.Same(t, first.LogsReceivers["a"], second.LogsReceivers["a"])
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
	clusterKeyDB1 = shard.StringKey("postgresql://127.0.0.1:5432/db1")
	clusterKeyDB2 = shard.StringKey("postgresql://127.0.0.1:5432/db2")
)

func clusteringTestOptions(t *testing.T, fake *fakeCluster, gotExports *cmp.Exports) cmp.Options {
	t.Helper()

	return cmp.Options{
		ID:     "test.postgres",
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
	args := multiDatabaseTestArgs()
	args.Clustering = cluster.ComponentBlock{Enabled: true}
	return args
}

func TestPostgres_Clustering_DistributesDatabases(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := multiDatabaseTestMockDB(t, "system-a")
	var connected []string
	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		connected = append(connected, dsn)
		return dbA, nil
	})
	require.NoError(t, err)

	// Only the owned database runs and connects.
	instances := c.loadInstances()
	require.Len(t, instances, 1)
	assert.Equal(t, "postgresql://127.0.0.1:5432/db1", instances[0].instanceKey)
	require.Len(t, connected, 1)
	assert.Contains(t, connected[0], "/db1")

	// Only the owned database exports its target.
	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 1)
	instance, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "postgresql://127.0.0.1:5432/db1", instance)

	// Both databases still export their logs receiver.
	require.Len(t, exported.LogsReceivers, 2)
}

func TestPostgres_Clustering_NotReadyOwnsNothing(t *testing.T) {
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

func TestPostgres_Clustering_DisabledOwnsEverything(t *testing.T) {
	// The cluster owns nothing locally, but with the clustering block
	// disabled the component must ignore it entirely.
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{}}
	var gotExports cmp.Exports

	args := clusteringTestArgs()
	args.Clustering.Enabled = false

	dbA := multiDatabaseTestMockDB(t, "system-a")
	dbB := multiDatabaseTestMockDB(t, "system-b")
	c, err := new(clusteringTestOptions(t, fake, &gotExports), args, func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "/db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	assert.Len(t, c.loadInstances(), 2)
}

func TestPostgres_Clustering_ReconcileOnOwnershipChange(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := multiDatabaseTestMockDB(t, "system-a")
	dbB := multiDatabaseTestMockDB(t, "system-b")
	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		if strings.Contains(dsn, "/db1") {
			return dbA, nil
		}
		return dbB, nil
	})
	require.NoError(t, err)

	before := c.loadInstances()
	require.Len(t, before, 1)
	require.Equal(t, "postgresql://127.0.0.1:5432/db1", before[0].instanceKey)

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
	assert.Equal(t, "postgresql://127.0.0.1:5432/db2", after[0].instanceKey)
	assert.Empty(t, before[0].collectors)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 1)
	instance, _ := exported.Targets[0].Get("instance")
	assert.Equal(t, "postgresql://127.0.0.1:5432/db2", instance)
}

func TestPostgres_Clustering_NotifyClusterChange(t *testing.T) {
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := multiDatabaseTestMockDB(t, "system-a")
	dbB := multiDatabaseTestMockDB(t, "system-b")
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
		return len(instances) == 1 && instances[0].instanceKey == "postgresql://127.0.0.1:5432/db2"
	}, 5*time.Second, 10*time.Millisecond)

	cancel()
	select {
	case <-runDone:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not exit after context cancellation")
	}
}

func TestPostgres_Clustering_SingleDatabaseStandby(t *testing.T) {
	// The single-DSN form participates in clustering too: a node that
	// doesn't own the database goes standby instead of collecting.
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{shard.StringKey("postgresql://127.0.0.1:5432/db"): false}}
	var gotExports cmp.Exports

	args := Arguments{
		DataSourceName:    "postgres://user:pass@127.0.0.1:5432/db?sslmode=disable",
		Clustering:        cluster.ComponentBlock{Enabled: true},
		DisableCollectors: []string{"query_details", "schema_details", "query_samples", "explain_plans"},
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

	// The standby node still exports the logs receiver and discards entries
	// sent to it, so upstream components don't block on a non-owning node.
	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.NotNil(t, exported.LogsReceiver)
	select {
	case exported.LogsReceiver.Chan() <- pumpTestEntry("dropped on standby"):
	case <-time.After(5 * time.Second):
		t.Fatal("send to the standby node's logs receiver blocked")
	}
}

func TestPostgres_Clustering_UpdateRecomputesOwnership(t *testing.T) {
	clusterKeyDB3 := shard.StringKey("postgresql://127.0.0.1:5432/db3")
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false, clusterKeyDB3: true}}
	var gotExports cmp.Exports

	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "/db3"):
			return multiDatabaseTestMockDB(t, "system-c"), nil
		default:
			return multiDatabaseTestMockDB(t, "system-a"), nil
		}
	})
	require.NoError(t, err)
	require.Len(t, c.loadInstances(), 1)

	// A config reload re-applies the ownership filter to the new database set.
	args := clusteringTestArgs()
	args.Databases = append(args.Databases, DatabaseArguments{Name: "c", DataSourceName: "postgres://user:pass@127.0.0.1:5432/db3?sslmode=disable"})
	require.NoError(t, c.Update(args))

	instances := c.loadInstances()
	require.Len(t, instances, 2)
	assert.ElementsMatch(t,
		[]string{"postgresql://127.0.0.1:5432/db1", "postgresql://127.0.0.1:5432/db3"},
		[]string{instances[0].instanceKey, instances[1].instanceKey})
}

func TestPostgres_Clustering_LookupErrorOwnsNothing(t *testing.T) {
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
	// Every database still exports its logs receiver.
	assert.Len(t, exported.LogsReceivers, 2)
}

func TestPostgres_Clustering_ReconcilePicksUpDatabasesAfterLookupError(t *testing.T) {
	fake := &fakeCluster{ready: true, err: assert.AnError}
	var gotExports cmp.Exports

	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "/db1"):
			return multiDatabaseTestMockDB(t, "system-a"), nil
		default:
			return multiDatabaseTestMockDB(t, "system-b"), nil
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
	assert.Equal(t, "postgresql://127.0.0.1:5432/db1", instances[0].instanceKey)
	assert.NotEmpty(t, instances[0].collectors)
}

func TestPostgres_Clustering_ClusterServiceDisabledOwnsEverything(t *testing.T) {
	// With the cluster service disabled, the component's clustering block must
	// be ignored. Lookups error until the node has joined as a participant after
	// its initial load, and that must not leave every database unowned.
	fake := &fakeCluster{ready: true, disabled: true, err: assert.AnError}
	var gotExports cmp.Exports

	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "/db1"):
			return multiDatabaseTestMockDB(t, "system-a"), nil
		default:
			return multiDatabaseTestMockDB(t, "system-b"), nil
		}
	})
	require.NoError(t, err)

	assert.Len(t, c.loadInstances(), 2)
}

func TestPostgres_Clustering_ReconcileMovesOnlyChangedDatabases(t *testing.T) {
	clusterKeyDB3 := shard.StringKey("postgresql://127.0.0.1:5432/db3")
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: true, clusterKeyDB3: false}}
	var gotExports cmp.Exports

	args := clusteringTestArgs()
	args.Databases = append(args.Databases, DatabaseArguments{Name: "c", DataSourceName: "postgres://user:pass@127.0.0.1:5432/db3?sslmode=disable"})

	c, err := new(clusteringTestOptions(t, fake, &gotExports), args, func(_ string, dsn string) (*sql.DB, error) {
		switch {
		case strings.Contains(dsn, "/db1"):
			return multiDatabaseTestMockDB(t, "system-a"), nil
		case strings.Contains(dsn, "/db2"):
			return multiDatabaseTestMockDB(t, "system-b"), nil
		default:
			return multiDatabaseTestMockDB(t, "system-c"), nil
		}
	})
	require.NoError(t, err)

	before := c.loadInstances()
	require.Len(t, before, 2)
	instA, instB := before[0], before[1]
	require.Equal(t, "postgresql://127.0.0.1:5432/db1", instA.instanceKey)
	require.Equal(t, "postgresql://127.0.0.1:5432/db2", instB.instanceKey)

	// db2 moves away and db3 moves in: db1 must keep running untouched.
	fake.owned = map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false, clusterKeyDB3: true}
	c.reconcileCluster()

	after := c.loadInstances()
	require.Len(t, after, 2)
	assert.Same(t, instA, after[0])
	assert.NotEmpty(t, instA.collectors)
	assert.Equal(t, "postgresql://127.0.0.1:5432/db3", after[1].instanceKey)
	assert.NotEmpty(t, after[1].collectors)
	assert.Empty(t, instB.collectors)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.Targets, 2)
	first, _ := exported.Targets[0].Get("instance")
	second, _ := exported.Targets[1].Get("instance")
	assert.Equal(t, []string{"postgresql://127.0.0.1:5432/db1", "postgresql://127.0.0.1:5432/db3"}, []string{first, second})
}

func TestPostgres_Clustering_NonOwnedReceiverDiscards(t *testing.T) {
	// A node that doesn't own a database still exports that database's logs
	// receiver and discards entries sent to it, so the cloud log pipelines
	// that fan out to every node can't block on non-owning nodes.
	fake := &fakeCluster{ready: true, owned: map[shard.Key]bool{clusterKeyDB1: true, clusterKeyDB2: false}}
	var gotExports cmp.Exports

	dbA := multiDatabaseTestMockDB(t, "system-a")
	c, err := new(clusteringTestOptions(t, fake, &gotExports), clusteringTestArgs(), func(_ string, _ string) (*sql.DB, error) {
		return dbA, nil
	})
	require.NoError(t, err)
	require.Len(t, c.loadInstances(), 1)

	exported, ok := gotExports.(Exports)
	require.True(t, ok)
	require.Len(t, exported.LogsReceivers, 2)
	require.Contains(t, exported.LogsReceivers, "b")

	for range 3 {
		select {
		case exported.LogsReceivers["b"].Chan() <- pumpTestEntry("dropped on non-owner"):
		case <-time.After(5 * time.Second):
			t.Fatal("send to a non-owned database's logs receiver blocked")
		}
	}
}

func Test_resolveExporterArgs(t *testing.T) {
	t.Run("embedded postgres exporter always sets statstatements limit to 100, regardless of default arguments", func(t *testing.T) {
		originalDefaultArguments := exporter_postgres.DefaultArguments
		t.Cleanup(func() {
			exporter_postgres.DefaultArguments = originalDefaultArguments
		})
		exporter_postgres.DefaultArguments.StatStatementFlags = &exporter_postgres.StatStatementFlags{Limit: 500}

		exporterArgs := resolveExporterArgs(nil)
		require.NotNil(t, exporterArgs.StatStatementFlags)
		assert.Equal(t, uint(100), exporterArgs.StatStatementFlags.Limit)
	})

	t.Run("no block at all defaults to defaultEnabledCollectors with default stat_statements limit", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter)
		assert.Equal(t, defaultEnabledCollectors, exporterArgs.EnabledCollectors)
		require.NotNil(t, exporterArgs.StatStatementFlags)
		assert.Equal(t, uint(100), exporterArgs.StatStatementFlags.Limit)
	})

	t.Run("block present with sub-block settings but enabled_collectors untouched", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			prometheus_exporter {
				stat_statements {
					limit = 50
				}
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter)
		assert.Equal(t, defaultEnabledCollectors, exporterArgs.EnabledCollectors)
		require.NotNil(t, exporterArgs.StatStatementFlags)
		assert.Equal(t, uint(50), exporterArgs.StatStatementFlags.Limit)
	})

	t.Run("explicit enabled_collectors wins outright", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			prometheus_exporter {
				enabled_collectors = ["wal"]
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter)
		assert.Equal(t, []string{"wal"}, exporterArgs.EnabledCollectors)
	})

	t.Run("explicit empty enabled_collectors treated as unset", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			prometheus_exporter {
				enabled_collectors = []
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter)
		assert.Equal(t, defaultEnabledCollectors, exporterArgs.EnabledCollectors)
	})

	t.Run("disable_default_metrics without enabled_collectors does not error and does not inject", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			prometheus_exporter {
				disable_default_metrics    = true
				custom_queries_config_path = "/etc/custom-queries.yml"
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		exporterArgs := resolveExporterArgs(args.PrometheusExporter)
		assert.Empty(t, exporterArgs.EnabledCollectors)
	})

	t.Run("disable_default_metrics with explicit enabled_collectors still errors", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			prometheus_exporter {
				disable_default_metrics    = true
				custom_queries_config_path = "/etc/custom-queries.yml"
				enabled_collectors         = ["wal"]
			}
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.ErrorContains(t, err, "enabled_collectors cannot be set when disable_default_metrics is true")
	})

	t.Run("database and user exclusions inherit top-level exclusions when nested exclusions are unset", func(t *testing.T) {
		userBlock := &PrometheusExporterArguments{
			StatStatementFlags: &exporter_postgres.StatStatementFlags{
				Limit: 50,
			},
		}

		exporterArgs := applyExporterExclusions(
			resolveExporterArgs(userBlock),
			[]string{"top_level"},
			nil,
			[]string{"top_level_user"},
			nil,
			sql.NullString{String: "current_user", Valid: true},
		)

		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1",
			"top_level",
		}, exporterArgs.AutoDiscovery.DatabaseDenylist)
		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1",
			"top_level",
		}, exporterArgs.StatStatementFlags.ExcludeDatabases)
		assert.Equal(t, []string{
			"azuresu", "cloudsqladmin", "db-o11y", "rdsadmin",
			"top_level_user", "current_user",
		}, exporterArgs.StatStatementFlags.ExcludeUsers)
		assert.Nil(t, userBlock.AutoDiscovery.DatabaseDenylist)
		assert.Nil(t, userBlock.StatStatementFlags.ExcludeDatabases)
		assert.Nil(t, userBlock.StatStatementFlags.ExcludeUsers)
	})

	t.Run("nested database and user exclusions override custom top-level exclusions while preserving default exclusions", func(t *testing.T) {
		userBlock := &PrometheusExporterArguments{
			AutoDiscovery: exporter_postgres.AutoDiscovery{
				DatabaseDenylist: []string{"autodiscovery_only"},
			},
			StatStatementFlags: &exporter_postgres.StatStatementFlags{
				ExcludeDatabases: []string{"stat_statements_only"},
				ExcludeUsers:     []string{"stat_statements_user"},
			},
		}

		exporterArgs := applyExporterExclusions(
			resolveExporterArgs(userBlock),
			[]string{"top_level"},
			nil,
			[]string{"top_level_user"},
			nil,
			sql.NullString{String: "current_user", Valid: true},
		)

		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1",
			"autodiscovery_only",
		}, exporterArgs.AutoDiscovery.DatabaseDenylist)
		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1",
			"stat_statements_only",
		}, exporterArgs.StatStatementFlags.ExcludeDatabases)
		assert.Equal(t, []string{
			"azuresu", "cloudsqladmin", "db-o11y", "rdsadmin",
			"stat_statements_user", "current_user",
		}, exporterArgs.StatStatementFlags.ExcludeUsers)
		assert.Equal(t, []string{"autodiscovery_only"}, userBlock.AutoDiscovery.DatabaseDenylist)
		assert.Equal(t, []string{"stat_statements_only"}, userBlock.StatStatementFlags.ExcludeDatabases)
		assert.Equal(t, []string{"stat_statements_user"}, userBlock.StatStatementFlags.ExcludeUsers)
	})

	t.Run("explicit empty nested exclusions override custom top-level exclusions while preserving default exclusions", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to = []
			prometheus_exporter {
				autodiscovery {
					database_denylist = []
				}
				stat_statements {
					exclude_databases = []
					exclude_users = []
				}
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.NotNil(t, args.PrometheusExporter)
		require.NotNil(t, args.PrometheusExporter.AutoDiscovery.DatabaseDenylist)
		require.NotNil(t, args.PrometheusExporter.StatStatementFlags)
		require.NotNil(t, args.PrometheusExporter.StatStatementFlags.ExcludeDatabases)
		require.NotNil(t, args.PrometheusExporter.StatStatementFlags.ExcludeUsers)

		exporterArgs := applyExporterExclusions(
			resolveExporterArgs(args.PrometheusExporter),
			[]string{"top_level"},
			nil,
			[]string{"top_level_user"},
			nil,
			sql.NullString{String: "current_user", Valid: true},
		)

		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1",
		}, exporterArgs.AutoDiscovery.DatabaseDenylist)
		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1",
		}, exporterArgs.StatStatementFlags.ExcludeDatabases)
		assert.Equal(t, []string{
			"azuresu", "cloudsqladmin", "db-o11y", "rdsadmin",
			"current_user",
		}, exporterArgs.StatStatementFlags.ExcludeUsers)
	})

	t.Run("database and user exclusions preserve default exclusions without configuration", func(t *testing.T) {
		exporterArgs := applyExporterExclusions(resolveExporterArgs(nil), nil, nil, nil, nil, sql.NullString{})

		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1",
		}, exporterArgs.AutoDiscovery.DatabaseDenylist)
		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1",
		}, exporterArgs.StatStatementFlags.ExcludeDatabases)
		assert.Equal(t, []string{
			"azuresu", "cloudsqladmin", "db-o11y", "rdsadmin",
		}, exporterArgs.StatStatementFlags.ExcludeUsers)
	})

	t.Run("include_databases and include_users remove matching default exclusions from exporter", func(t *testing.T) {
		exporterArgs := applyExporterExclusions(
			resolveExporterArgs(nil),
			defaultExcludedDatabases(),
			[]string{"rdsadmin", "app_db"},
			defaultExcludedUsers(),
			[]string{"rdsadmin", "app_user"},
			sql.NullString{},
		)

		assert.Equal(t, []string{"rdsadmin", "app_db"}, exporterArgs.AutoDiscovery.DatabaseAllowlist)
		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "template0", "template1",
		}, exporterArgs.AutoDiscovery.DatabaseDenylist)
		assert.Equal(t, []string{
			"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "template0", "template1",
		}, exporterArgs.StatStatementFlags.ExcludeDatabases)
		assert.Equal(t, []string{
			"azuresu", "cloudsqladmin", "db-o11y",
		}, exporterArgs.StatStatementFlags.ExcludeUsers)
	})
}

func Test_buildExporterCollectorFilters(t *testing.T) {
	excludedDatabases := []string{"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1"}
	excludedUsers := []string{"azuresu", "cloudsqladmin", "db-o11y", "rdsadmin", "alloy_monitor"}

	excludedDatabasesWithoutRDSAdmin := []string{"azure_maintenance", "alloydbadmin", "alloydbmetadata", "azure_sys", "cloudsqladmin", "template0", "template1"}

	tests := []struct {
		name     string
		config   string
		expected exporterCollectorFilters
	}{
		{
			name: "defaults give every collector the exclusions and no inclusions",
			expected: exporterCollectorFilters{
				statStatements: pg_collector.StatStatementsConfig{
					Limit:            100,
					ExcludeDatabases: excludedDatabases,
					ExcludeUsers:     excludedUsers,
				},
				statDatabase: pg_collector.StatDatabaseConfig{ExcludeDatabases: excludedDatabases},
				locks:        pg_collector.LocksConfig{ExcludeDatabases: excludedDatabases},
			},
		},
		{
			name: "top-level database filters reach all three collectors",
			config: `
				include_databases = ["orders"]
				exclude_databases = ["legacy"]
			`,
			expected: exporterCollectorFilters{
				statStatements: pg_collector.StatStatementsConfig{
					Limit:            100,
					IncludeDatabases: []string{"orders"},
					ExcludeDatabases: append(slices.Clone(excludedDatabases), "legacy"),
					ExcludeUsers:     excludedUsers,
				},
				statDatabase: pg_collector.StatDatabaseConfig{
					IncludeDatabases: []string{"orders"},
					ExcludeDatabases: append(slices.Clone(excludedDatabases), "legacy"),
				},
				locks: pg_collector.LocksConfig{
					IncludeDatabases: []string{"orders"},
					ExcludeDatabases: append(slices.Clone(excludedDatabases), "legacy"),
				},
			},
		},
		{
			name:   "an included default-excluded database is removed from the exclusions",
			config: `include_databases = ["orders", "rdsadmin"]`,
			expected: exporterCollectorFilters{
				statStatements: pg_collector.StatStatementsConfig{
					Limit:            100,
					IncludeDatabases: []string{"orders", "rdsadmin"},
					ExcludeDatabases: excludedDatabasesWithoutRDSAdmin,
					ExcludeUsers:     excludedUsers,
				},
				statDatabase: pg_collector.StatDatabaseConfig{
					IncludeDatabases: []string{"orders", "rdsadmin"},
					ExcludeDatabases: excludedDatabasesWithoutRDSAdmin,
				},
				locks: pg_collector.LocksConfig{
					IncludeDatabases: []string{"orders", "rdsadmin"},
					ExcludeDatabases: excludedDatabasesWithoutRDSAdmin,
				},
			},
		},
		{
			name: "a nested autodiscovery allowlist doesn't reach the collector filters",
			config: `
				prometheus_exporter {
					autodiscovery {
						database_allowlist = ["orders", "rdsadmin"]
					}
				}
			`,
			expected: exporterCollectorFilters{
				statStatements: pg_collector.StatStatementsConfig{
					Limit:            100,
					ExcludeDatabases: excludedDatabases,
					ExcludeUsers:     excludedUsers,
				},
				statDatabase: pg_collector.StatDatabaseConfig{ExcludeDatabases: excludedDatabases},
				locks:        pg_collector.LocksConfig{ExcludeDatabases: excludedDatabases},
			},
		},
		{
			name:   "an included current user stays in include_users and in exclude_users",
			config: `include_users = ["app_user", "alloy_monitor"]`,
			expected: exporterCollectorFilters{
				statStatements: pg_collector.StatStatementsConfig{
					Limit:            100,
					ExcludeDatabases: excludedDatabases,
					IncludeUsers:     []string{"app_user", "alloy_monitor"},
					ExcludeUsers:     excludedUsers,
				},
				statDatabase: pg_collector.StatDatabaseConfig{ExcludeDatabases: excludedDatabases},
				locks:        pg_collector.LocksConfig{ExcludeDatabases: excludedDatabases},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := `
				data_source_name = "postgresql://user:pass@localhost:5432/db"
				forward_to       = []
			` + tt.config
			var args Arguments
			require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
			exporterArgs := applyExporterExclusions(
				resolveExporterArgs(args.PrometheusExporter),
				args.ExcludeDatabases,
				args.IncludeDatabases,
				args.ExcludeUsers,
				args.IncludeUsers,
				sql.NullString{String: "alloy_monitor", Valid: true},
			)

			assert.Equal(t, tt.expected, buildExporterCollectorFilters(args, exporterArgs))
		})
	}
}

func Test_query_details_stat_statements_different_limits_warning(t *testing.T) {
	t.Run("logs warning when query_details enabled, stat_statements enabled, and limits differ", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 200},
			PrometheusExporter:    &PrometheusExporterArguments{StatStatementFlags: &exporter_postgres.StatStatementFlags{Limit: 50}},
		}

		require.NoError(t, c.Update(args))

		assert.Contains(t, logs.String(), "query_details and prometheus_exporter stat_statements limits differ")
		assert.Contains(t, logs.String(), "query_details_limit=200")
		assert.Contains(t, logs.String(), "stat_statements_limit=50")
	})

	t.Run("does not log warning when query_details is disabled", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:     alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			DisableCollectors:  []string{collector.QueryDetailsCollector},
			PrometheusExporter: &PrometheusExporterArguments{StatStatementFlags: &exporter_postgres.StatStatementFlags{Limit: 50}},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter stat_statements limits differ")
	})

	t.Run("does not log warning when embedded postgres exporter not used", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			Targets:               []discovery.Target{discovery.NewTargetFromMap(map[string]string{"job": "external"})},
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 200},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter stat_statements limits differ")
	})

	t.Run("does not log warning when stat_statements is disabled", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 200},
			PrometheusExporter:    &PrometheusExporterArguments{DisableDefaultMetrics: true, CustomQueriesConfigPath: "/etc/custom-queries.yml"},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter stat_statements limits differ")
	})

	t.Run("does not log warning when enabled_collectors excludes stat_statements", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 200},
			PrometheusExporter: &PrometheusExporterArguments{
				EnabledCollectors:  []string{"wal"},
				StatStatementFlags: &exporter_postgres.StatStatementFlags{Limit: 50},
			},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter stat_statements limits differ")
	})

	t.Run("does not log warning when limits match", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for limit warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			// PrometheusExporter falls to default 100
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "query_details and prometheus_exporter stat_statements limits differ")
	})
}

func Test_exclusions_exporter_mismatch_warning(t *testing.T) {
	t.Run("logs warnings when autodiscovery and stat_statements exclusions differ from top-level", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			ExcludeDatabases:      []string{"top_level_db"},
			ExcludeUsers:          []string{"top_level_user"},
			PrometheusExporter: &PrometheusExporterArguments{
				AutoDiscovery: exporter_postgres.AutoDiscovery{
					DatabaseDenylist: []string{"autodiscovery_db"},
				},
				StatStatementFlags: &exporter_postgres.StatStatementFlags{
					Limit:            100,
					ExcludeDatabases: []string{"stat_statements_db"},
					ExcludeUsers:     []string{"stat_statements_user"},
				},
			},
		}

		require.NoError(t, c.Update(args))

		assert.Contains(t, logs.String(), "exclude_databases and prometheus_exporter autodiscovery database_denylist differ; prefer setting top-level exclude_databases only")
		assert.Contains(t, logs.String(), "exclude_databases and prometheus_exporter stat_statements exclude_databases differ; prefer setting top-level exclude_databases only")
		assert.Contains(t, logs.String(), "exclude_users and prometheus_exporter stat_statements exclude_users differ; prefer setting top-level exclude_users only")
	})

	t.Run("does not log warning when nested exclusions are unset", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			ExcludeDatabases:      []string{"postgres"},
			ExcludeUsers:          []string{"custom_user"},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "differ; prefer setting top-level")
	})

	t.Run("does not log warning when nested exclusions resolve to the same set in different order", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			ExcludeDatabases:      []string{"db_a", "db_b"},
			ExcludeUsers:          []string{"user_a", "user_b"},
			PrometheusExporter: &PrometheusExporterArguments{
				AutoDiscovery: exporter_postgres.AutoDiscovery{
					DatabaseDenylist: []string{"db_b", "rdsadmin", "db_a"},
				},
				StatStatementFlags: &exporter_postgres.StatStatementFlags{
					Limit:            100,
					ExcludeDatabases: []string{"db_b", "db_a"},
					ExcludeUsers:     []string{"user_b", "rdsadmin", "user_a"},
				},
			},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "differ; prefer setting top-level")
	})

	t.Run("does not log warning when embedded postgres exporter not used", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:   alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			Targets:          []discovery.Target{discovery.NewTargetFromMap(map[string]string{"job": "external"})},
			ExcludeDatabases: []string{"postgres"},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "differ; prefer setting top-level")
	})

	t.Run("does not log stat_statements exclusion warnings when stat_statements is disabled", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			PrometheusExporter: &PrometheusExporterArguments{
				EnabledCollectors: []string{"wal"},
				StatStatementFlags: &exporter_postgres.StatStatementFlags{
					ExcludeDatabases: []string{"stat_statements_db"},
					ExcludeUsers:     []string{"stat_statements_user"},
				},
			},
		}

		require.NoError(t, c.Update(args))

		assert.NotContains(t, logs.String(), "stat_statements exclude_databases differ")
		assert.NotContains(t, logs.String(), "stat_statements exclude_users differ")
	})

	t.Run("logs warning when autodiscovery database_allowlist differs from top-level include_databases", func(t *testing.T) {
		var logs bytes.Buffer
		c := newTestComponent(t, func(_, _ string) (*sql.DB, error) {
			return nil, fmt.Errorf("connection skipped for exclusion warning test")
		})
		c.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		defer c.stopPumps()
		args := Arguments{
			DataSourceName:        alloytypes.Secret("postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"),
			QueryDetailsArguments: QueryDetailsArguments{StatementsLimit: 100},
			IncludeDatabases:      []string{"top_level_db"},
			PrometheusExporter: &PrometheusExporterArguments{
				AutoDiscovery: exporter_postgres.AutoDiscovery{
					DatabaseAllowlist: []string{"autodiscovery_db"},
				},
			},
		}

		require.NoError(t, c.Update(args))

		assert.Contains(t, logs.String(), "include_databases and prometheus_exporter autodiscovery database_allowlist differ; prefer setting top-level include_databases only")
	})
}

func TestValidate_IncludeAndExcludeDatabasesAndUsers(t *testing.T) {
	t.Run("rejects overlapping include_databases and exclude_databases", func(t *testing.T) {
		cfg := `
			data_source_name  = "postgresql://user:pass@localhost:5432/db"
			forward_to        = []
			include_databases = ["app_db", "shared_db"]
			exclude_databases = ["other_db", "shared_db"]
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.EqualError(t, err, `include_databases and exclude_databases cannot both contain "shared_db"`)
	})

	t.Run("rejects overlapping include_users and exclude_users", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to       = []
			include_users    = ["app_user", "shared_user"]
			exclude_users    = ["other_user", "shared_user"]
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.EqualError(t, err, `include_users and exclude_users cannot both contain "shared_user"`)
	})

	t.Run("accepts include_databases overlapping default exclude_databases when not explicitly excluded", func(t *testing.T) {
		cfg := `
			data_source_name  = "postgresql://user:pass@localhost:5432/db"
			forward_to        = []
			include_databases = ["app_db", "rdsadmin"]
			exclude_databases = ["legacy_only"]
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.Equal(t, []string{"app_db", "rdsadmin"}, args.IncludeDatabases)
	})

	t.Run("rejects include_databases overlapping always-excluded databases", func(t *testing.T) {
		cfg := `
			data_source_name  = "postgresql://user:pass@localhost:5432/db"
			forward_to        = []
			include_databases = ["app_db", "azure_maintenance"]
			exclude_databases = ["legacy_only"]
		`
		var args Arguments
		err := syntax.Unmarshal([]byte(cfg), &args)
		require.EqualError(t, err, `include_databases and exclude_databases cannot both contain "azure_maintenance"`)
	})

	t.Run("accepts include_users overlapping default exclude_users when not explicitly excluded", func(t *testing.T) {
		cfg := `
			data_source_name = "postgresql://user:pass@localhost:5432/db"
			forward_to       = []
			include_users    = ["app_user", "rdsadmin"]
			exclude_users    = ["legacy_only"]
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.Equal(t, []string{"app_user", "rdsadmin"}, args.IncludeUsers)
	})

	t.Run("accepts disjoint include and exclude lists", func(t *testing.T) {
		cfg := `
			data_source_name  = "postgresql://user:pass@localhost:5432/db"
			forward_to        = []
			include_databases = ["app_db"]
			exclude_databases = ["legacy_db"]
			include_users     = ["app_user"]
			exclude_users     = ["legacy_user"]
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.Equal(t, []string{"app_db"}, args.IncludeDatabases)
		require.Equal(t, []string{"app_user"}, args.IncludeUsers)
	})

	t.Run("accepts include lists overlapping nested stat_statements exclude lists", func(t *testing.T) {
		cfg := `
			data_source_name  = "postgresql://user:pass@localhost:5432/db"
			forward_to        = []
			include_databases = ["app_db", "shared_db"]
			include_users     = ["app_user", "shared_user"]
			prometheus_exporter {
				stat_statements {
					exclude_databases = ["shared_db"]
					exclude_users     = ["shared_user"]
				}
			}
		`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
		require.Equal(t, []string{"app_db", "shared_db"}, args.IncludeDatabases)
		require.Equal(t, []string{"app_user", "shared_user"}, args.IncludeUsers)
	})
}

func TestValidate_DSNParseErrorOmitsCredentials(t *testing.T) {
	tests := []struct {
		name    string
		dsn     string
		secrets []string
	}{
		{
			// The URL parser reads ":s3" as an invalid port, which it quotes
			// together with the whole DSN.
			name:    "unescaped slash in the password",
			dsn:     "postgres://app:s3/cr3t@db.example.com/orders",
			secrets: []string{"s3/cr3t", ":s3", "cr3t"},
		},
		{
			name:    "encoded space in the password",
			dsn:     "postgres://app:s3%20cr3t@db.example.com/orders",
			secrets: []string{"s3 cr3t", "s3%20cr3t", "cr3t"},
		},
	}

	for _, tc := range tests {
		forms := map[string]Arguments{
			"data_source_name":        {DataSourceName: alloytypes.Secret(tc.dsn)},
			"database_instance block": {Databases: []DatabaseArguments{{Name: "orders", DataSourceName: alloytypes.Secret(tc.dsn)}}},
		}
		for form, args := range forms {
			t.Run(tc.name+"/"+form, func(t *testing.T) {
				err := args.Validate()
				require.ErrorContains(t, err, "cannot parse DSN")
				require.NotContains(t, err.Error(), tc.dsn)
				for _, secret := range tc.secrets {
					require.NotContains(t, err.Error(), secret)
				}
			})
		}
	}
}
