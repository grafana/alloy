package collector

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/DataDog/go-sqllexer"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/component/database_observability/postgres/fingerprint"
	"github.com/grafana/alloy/internal/util"
)

func TestQueryDetails(t *testing.T) {
	// The goroutine which deletes expired entries runs indefinitely,
	// see https://github.com/hashicorp/golang-lru/blob/v2.0.7/expirable/expirable_lru.go#L79-L80
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	testcases := []struct {
		name                string
		eventStatementsRows [][]driver.Value
		logsLabels          []model.LabelSet
		logsLines           []string
		tableRegistry       *TableRegistry
	}{
		{
			name: "query too large for one log entry is cut in the association but tables after the cut are still parsed",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM some_table WHERE id IN (" + strings.Repeat("$1,", 100000) + "$2) AND x IN (SELECT id FROM tail_table)",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="` + ("SELECT * FROM some_table WHERE id IN (" + strings.Repeat("$1,", 100000))[:database_observability.MaxQueryTextLogBytes-len("...")] + `..." querytext_truncated="true" querytext_original_bytes="300078" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":true},{\"table\":\"tail_table\",\"validated\":false}]"`,
			},
			tableRegistry: &TableRegistry{
				tables: map[database]map[schema]map[table]struct{}{
					"some_database": {
						"public": {
							"some_table": struct{}{},
						},
					},
				},
			},
		},
		{
			name: "select query",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM some_table WHERE id = $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":true}]"`,
			},
			tableRegistry: &TableRegistry{
				tables: map[database]map[schema]map[table]struct{}{
					"some_database": {
						"public": {
							"some_table": struct{}{},
						},
					},
				},
			},
		},
		{
			name: "select query with schema-qualified table",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM public.users WHERE id = $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM public.users WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"public.users\",\"validated\":true}]"`,
			},
			tableRegistry: &TableRegistry{
				tables: map[database]map[schema]map[table]struct{}{
					"some_database": {
						"public": {
							"users": struct{}{},
						},
					},
				},
			},
		},
		{
			name: "select query with uppercase table name matches lowercase registry",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM SOME_TABLE WHERE id = $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM SOME_TABLE WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":true}]"`,
			},
			tableRegistry: &TableRegistry{
				tables: map[database]map[schema]map[table]struct{}{
					"some_database": {
						"public": {
							"some_table": struct{}{}, // lowercase in registry
						},
					},
				},
			},
		},
		{
			name: "select query with uppercase schema-qualified name matches lowercase registry",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM PUBLIC.USERS WHERE id = $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM PUBLIC.USERS WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"public.users\",\"validated\":true}]"`,
			},
			tableRegistry: &TableRegistry{
				tables: map[database]map[schema]map[table]struct{}{
					"some_database": {
						"public": {
							"users": struct{}{}, // lowercase in registry
						},
					},
				},
			},
		},
		{
			name: "select query with mixed case table name matches lowercase registry",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM MyTable WHERE id = $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM MyTable WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"mytable\",\"validated\":true}]"`,
			},
			tableRegistry: &TableRegistry{
				tables: map[database]map[schema]map[table]struct{}{
					"some_database": {
						"public": {
							"mytable": struct{}{}, // lowercase in registry
						},
					},
				},
			},
		},
		{
			name: "select query containing with",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"WITH some_with_table AS (SELECT * FROM some_table WHERE id = $1) SELECT * FROM some_with_table",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="WITH some_with_table AS (SELECT * FROM some_table WHERE id = $1) SELECT * FROM some_with_table" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "insert query",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"INSERT INTO some_table (id, name) VALUES (...)",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="INSERT INTO some_table (id, name) VALUES (...)" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "insert query containing with",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"WITH some_with_table AS (SELECT id, name FROM some_other_table WHERE id = $1) INSERT INTO some_table (id, name) SELECT id, name FROM some_with_table",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="WITH some_with_table AS (SELECT id, name FROM some_other_table WHERE id = $1) INSERT INTO some_table (id, name) SELECT id, name FROM some_with_table" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_other_table\",\"validated\":false},{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "update query",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"UPDATE some_table SET active = false, reason = ? WHERE id = $1 AND name = $2",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="UPDATE some_table SET active = false, reason = ? WHERE id = $1 AND name = $2" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "delete query",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"DELETE FROM some_table WHERE id = $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="DELETE FROM some_table WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "delete query containing with",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"WITH some_with_table AS (SELECT id, name FROM some_other_table WHERE id = $1) DELETE FROM some_table WHERE id IN (SELECT id FROM some_with_table)",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="WITH some_with_table AS (SELECT id, name FROM some_other_table WHERE id = $1) DELETE FROM some_table WHERE id IN (SELECT id FROM some_with_table)" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_other_table\",\"validated\":false},{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "join two tables",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT t.id, t.val1, o.val2 FROM some_table t INNER JOIN other_table AS o ON t.id = o.id WHERE o.val2 = $1 ORDER BY t.val1 DESC",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT t.id, t.val1, o.val2 FROM some_table t INNER JOIN other_table AS o ON t.id = o.id WHERE o.val2 = $1 ORDER BY t.val1 DESC" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false},{\"table\":\"other_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "truncated query",
			eventStatementsRows: [][]driver.Value{{
				"xyz456",
				"INSERT INTO some_table...",
				"some_database",
			}, {
				"abc123",
				"SELECT * FROM another_table WHERE id = $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="xyz456" querytext="INSERT INTO some_table..." datname="some_database"`,
				`level="info" queryid="xyz456" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
				`level="info" queryid="abc123" querytext="SELECT * FROM another_table WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"another_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "truncated with properly closed comment",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM some_table WHERE id = $1 AND name =",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE id = $1 AND name =" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "start transaction",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"START TRANSACTION",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="START TRANSACTION" datname="some_database"`,
			},
		},
		{
			name: "sql parse error",
			eventStatementsRows: [][]driver.Value{{
				"xyz456",
				"not valid sql",
				"some_database",
			}, {
				"abc123",
				"SELECT * FROM some_table WHERE id = $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="xyz456" querytext="not valid sql" datname="some_database"`,
				`level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "multiple schemas",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM some_table WHERE id = $1",
				"some_database",
			}, {
				"abc123",
				"SELECT * FROM some_table WHERE id = $1",
				"other_schema",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE id = $1" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
				`level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE id = $1" datname="other_schema"`,
				`level="info" queryid="abc123" datname="other_schema" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "subquery and union",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM (SELECT id, name FROM employees_us_east UNION SELECT id, name FROM employees_us_west) AS employees_us UNION SELECT id, name FROM employees_emea",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM (SELECT id, name FROM employees_us_east UNION SELECT id, name FROM employees_us_west) AS employees_us UNION SELECT id, name FROM employees_emea" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"employees_us_east\",\"validated\":false},{\"table\":\"employees_us_west\",\"validated\":false},{\"table\":\"employees_emea\",\"validated\":false}]"`,
			},
		},
		{
			name: "show create table",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SHOW CREATE TABLE some_table",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SHOW CREATE TABLE some_table" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "show variables",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SHOW VARIABLES LIKE $1",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SHOW VARIABLES LIKE $1" datname="some_database"`,
			},
		},
		{
			name: "query is truncated",
			eventStatementsRows: [][]driver.Value{{
				"abc123",
				"SELECT * FROM some_table WHERE",
				"some_database",
			}},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE" datname="some_database"`,
				`level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`,
			},
		},
		{
			name: "correctly escape quoted queries",
			eventStatementsRows: [][]driver.Value{
				{
					"3871016669222913500",
					`SELECT "pizza_to_ingredients"."pizza_id", "i"."id", "i"."name", "i"."calories_per_slice", "i"."vegetarian", "i"."type" FROM "ingredients" AS "i" JOIN "pizza_to_ingredients" AS "pizza_to_ingredients" ON ("pizza_to_ingredients"."pizza_id") IN ($1) WHERE ("i"."id" = "pizza_to_ingredients"."ingredient_id")`,
					"quickpizza",
				},
				{
					"7865322458849960000",
					`SELECT "quote"."name" FROM "quotes" AS "quote"`,
					"quickpizza",
				},
				{
					"5775615007769463000",
					`SELECT "classical_name"."name" FROM "classical_names" AS "classical_name"`,
					"quickpizza",
				},
				{
					"7007034463187741000",
					`SELECT "dough"."id", "dough"."name", "dough"."calories_per_slice" FROM "doughs" AS "dough"`,
					"quickpizza",
				},
			},
			logsLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
				{"op": database_observability.OP_QUERY_ASSOCIATION},
				{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2},
			},
			logsLines: []string{
				`level="info" queryid="3871016669222913500" querytext="SELECT \"pizza_to_ingredients\".\"pizza_id\", \"i\".\"id\", \"i\".\"name\", \"i\".\"calories_per_slice\", \"i\".\"vegetarian\", \"i\".\"type\" FROM \"ingredients\" AS \"i\" JOIN \"pizza_to_ingredients\" AS \"pizza_to_ingredients\" ON (\"pizza_to_ingredients\".\"pizza_id\") IN ($1) WHERE (\"i\".\"id\" = \"pizza_to_ingredients\".\"ingredient_id\")" datname="quickpizza"`,
				`level="info" queryid="3871016669222913500" datname="quickpizza" tables="[{\"table\":\"ingredients\",\"validated\":false},{\"table\":\"pizza_to_ingredients\",\"validated\":false}]"`,
				`level="info" queryid="7865322458849960000" querytext="SELECT \"quote\".\"name\" FROM \"quotes\" AS \"quote\"" datname="quickpizza"`,
				`level="info" queryid="7865322458849960000" datname="quickpizza" tables="[{\"table\":\"quotes\",\"validated\":false}]"`,
				`level="info" queryid="5775615007769463000" querytext="SELECT \"classical_name\".\"name\" FROM \"classical_names\" AS \"classical_name\"" datname="quickpizza"`,
				`level="info" queryid="5775615007769463000" datname="quickpizza" tables="[{\"table\":\"classical_names\",\"validated\":false}]"`,
				`level="info" queryid="7007034463187741000" querytext="SELECT \"dough\".\"id\", \"dough\".\"name\", \"dough\".\"calories_per_slice\" FROM \"doughs\" AS \"dough\"" datname="quickpizza"`,
				`level="info" queryid="7007034463187741000" datname="quickpizza" tables="[{\"table\":\"doughs\",\"validated\":false}]"`,
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			lokiClient := loki.NewCollectingHandler()

			collector, err := NewQueryDetails(QueryDetailsArguments{
				DB:              db,
				CollectInterval: time.Second,
				StatementsLimit: 100,
				EntryHandler:    lokiClient,
				TableRegistry:   tc.tableRegistry,
				Logger:          util.TestAlloyLogger(t).Slog(),
			})
			require.NoError(t, err)
			require.NotNil(t, collector)

			mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
				WillReturnRows(
					sqlmock.NewRows([]string{
						"queryid",
						"query",
						"datname",
					}).AddRows(
						tc.eventStatementsRows...,
					),
				)

			err = collector.Start(t.Context())
			require.NoError(t, err)

			require.Eventually(t, func() bool {
				return len(lokiClient.Received()) == len(tc.logsLines)
			}, 5*time.Second, 100*time.Millisecond)

			collector.Stop()
			lokiClient.Stop()

			require.Eventually(t, func() bool {
				return collector.Stopped()
			}, 5*time.Second, 100*time.Millisecond)

			err = mock.ExpectationsWereMet()
			require.NoError(t, err)

			lokiEntries := lokiClient.Received()
			require.Equal(t, len(tc.logsLines), len(lokiEntries))
			for i, entry := range lokiEntries {
				require.Equal(t, tc.logsLabels[i], entry.Labels)
				require.Equal(t, tc.logsLines[i], entry.Line)
			}
		})
	}
}

func TestQueryDetails_ThrottlesWithinEmitInterval(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	logs := loki.NewCollectingHandler()
	defer logs.Stop()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		StatementsLimit: 100,
		EntryHandler:    logs,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	base := time.Now()
	c.now = func() time.Time { return base }
	key := queryDetailsKey{database: database("some_database"), queryID: "abc123"}
	query := fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)
	poll := func() {
		t.Helper()
		mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(
			sqlmock.NewRows([]string{"queryid", "query", "datname"}).AddRow(
				"abc123", "SELECT * FROM some_table", "some_database",
			),
		)
		require.NoError(t, c.fetchAndAssociate(t.Context()))
	}

	// First cycle emits the association + parsed table (2 entries).
	poll()
	require.Equal(t, base, c.lastEmittedAt[key])

	// Second cycle within EmitInterval: the query still runs but nothing new is emitted.
	c.now = func() time.Time { return base.Add(database_observability.EmitInterval / 2) }
	poll()
	require.Equal(t, base, c.lastEmittedAt[key])

	// Once EmitInterval has elapsed, the query is emitted again (2 more entries).
	afterInterval := base.Add(database_observability.EmitInterval + time.Minute)
	c.now = func() time.Time { return afterInterval }
	poll()
	require.Equal(t, afterInterval, c.lastEmittedAt[key])

	require.NoError(t, mock.ExpectationsWereMet())
	logs.Stop()
	require.Len(t, logs.Received(), 4)
}

func TestQueryDetails_RetriesWhenSchemaRegistryIsNotReady(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	logs := loki.NewCollectingHandler()
	defer logs.Stop()

	tableRegistry := NewTableRegistry()
	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		StatementsLimit: 100,
		EntryHandler:    logs,
		TableRegistry:   tableRegistry,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	base := time.Now()
	c.now = func() time.Time { return base }
	key := queryDetailsKey{database: database("some_database"), queryID: "abc123"}
	query := fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)
	poll := func() {
		t.Helper()
		mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(
			sqlmock.NewRows([]string{"queryid", "query", "datname"}).AddRow(
				"abc123", "SELECT * FROM some_table", "some_database",
			),
		)
		require.NoError(t, c.fetchAndAssociate(t.Context()))
	}

	// Poll 1: database is not yet in tableRegistry; emit immediately with validated="false"
	// and mark the query as pending validation.
	poll()
	require.Eventually(t, func() bool { return len(logs.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, base, c.lastEmittedAt[key])
	require.Contains(t, c.unvalidated, key)

	entries := logs.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[0].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
	require.Equal(t, `level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`, entries[1].Line)

	// Poll 2: still within EmitInterval, and database metadata is still absent;
	// throttled so it does not re-emit on every cycle.
	c.now = func() time.Time { return base.Add(time.Minute) }
	poll()
	require.Equal(t, base, c.lastEmittedAt[key])
	require.Contains(t, c.unvalidated, key)

	// Poll 3: within EmitInterval, once this database's metadata arrives,
	// bypass EmitInterval once to re-emit with validated="true".
	tableRegistry.SetTablesForDatabase(database("some_database"), []*tableInfo{
		{database: "some_database", schema: "public", tableName: "some_table"},
	})
	readyAt := base.Add(2 * time.Minute)
	c.now = func() time.Time { return readyAt }
	poll()
	require.Eventually(t, func() bool { return len(logs.Received()) == 4 }, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, readyAt, c.lastEmittedAt[key])
	require.NotContains(t, c.unvalidated, key)

	entries = logs.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[2].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[3].Labels)
	require.Equal(t, `level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":true}]"`, entries[3].Line)

	// Poll 4: within EmitInterval and already validated; throttled normally.
	c.now = func() time.Time { return base.Add(4 * time.Minute) }
	poll()
	require.Equal(t, readyAt, c.lastEmittedAt[key])

	require.NoError(t, mock.ExpectationsWereMet())
	logs.Stop()
	require.Len(t, logs.Received(), 4)
}

func TestQueryDetails_Throttling(t *testing.T) {
	t.Run("same queryid is throttled independently per database", func(t *testing.T) {
		defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logs := loki.NewCollectingHandler()
		defer logs.Stop()

		c, err := NewQueryDetails(QueryDetailsArguments{
			DB: db, StatementsLimit: 100, EntryHandler: logs, Logger: util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		startTime := time.Now()
		query := fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)
		poll := func(elapsed time.Duration, databases ...string) {
			t.Helper()
			c.now = func() time.Time { return startTime.Add(elapsed) }
			rows := sqlmock.NewRows([]string{"queryid", "query", "datname"})
			for _, databaseName := range databases {
				rows.AddRow("abc123", "SELECT * FROM some_table", databaseName)
			}
			mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(rows)
			require.NoError(t, c.fetchAndAssociate(t.Context()))
		}

		poll(0, "some_database")
		poll(time.Minute, "some_database", "another_database") // assertion below shows "some_database" query is throttled

		logs.Stop()
		entries := logs.Received()
		require.Len(t, entries, 4)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[0].Labels)
		require.Contains(t, entries[0].Line, `datname="some_database"`)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
		require.Contains(t, entries[1].Line, `datname="some_database"`)

		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[2].Labels)
		require.Contains(t, entries[2].Line, `datname="another_database"`)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[3].Labels)
		require.Contains(t, entries[3].Line, `datname="another_database"`)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("distinct fingerprints for one query ID are throttled independently", func(t *testing.T) {
		if !fingerprint.Supported() {
			t.Skip("SQL fingerprinting requires cgo")
		}

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logs := loki.NewCollectingHandler()
		defer logs.Stop()
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB: db, StatementsLimit: 100, EntryHandler: logs, EnableErrorLogsProcessing: true, Logger: util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		start := time.Now()
		poll := func(elapsed time.Duration) {
			t.Helper()
			c.now = func() time.Time { return start.Add(elapsed) }
			mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).
				WithoutArgs().RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"queryid", "query", "datname"}).
					AddRow("42", "SELECT * FROM public.orders", "shop").
					AddRow("42", "SELECT * FROM orders", "shop"))
			require.NoError(t, c.fetchAndAssociate(t.Context()))
		}
		poll(0)
		poll(time.Minute) // assertions below show each distinct fingerprint should emit once, then are throttled

		logs.Stop()
		entries := logs.Received()
		assert.Len(t, entries, 4)
		assert.Equal(t, `level="info" queryid="42" query_fingerprint="c45448dacfb2d995" querytext="SELECT * FROM public.orders" datname="shop"`, entries[0].Line)
		assert.Equal(t, `level="info" queryid="42" query_fingerprint="64cce419496f059b" querytext="SELECT * FROM orders" datname="shop"`, entries[2].Line)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query is throttled for EmitInterval time period", func(t *testing.T) {
		defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logs := loki.NewCollectingHandler()
		defer logs.Stop()
		tableRegistry := NewTableRegistry()
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB: db, StatementsLimit: 100, EntryHandler: logs, TableRegistry: tableRegistry, Logger: util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		startTime := time.Now()
		key := queryDetailsKey{database: database("some_database"), queryID: "abc123"}
		query := fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)
		poll := func(elapsed time.Duration, includeQuery bool) {
			t.Helper()
			c.now = func() time.Time { return startTime.Add(elapsed) }
			rows := sqlmock.NewRows([]string{"queryid", "query", "datname"})
			if includeQuery {
				rows.AddRow("abc123", "SELECT * FROM some_table", "some_database")
			}
			mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(rows)
			require.NoError(t, c.fetchAndAssociate(t.Context()))
		}

		// Poll 1: successful scan finds query, emits it, and records it for throttling
		poll(0, true)
		require.Equal(t, startTime, c.lastEmittedAt[key])

		// Poll 2: successful scan, query no longer present
		poll(database_observability.EmitInterval/3, false)
		require.Equal(t, startTime, c.lastEmittedAt[key])

		// Poll 3: query is back before EmitInterval expires: stays throttled
		poll(2*database_observability.EmitInterval/3, true)
		require.Equal(t, startTime, c.lastEmittedAt[key])

		// Poll 4: query is present, EmitInterval has expired, query is emitted again
		poll(database_observability.EmitInterval+time.Second, true)
		require.Equal(t, startTime.Add(database_observability.EmitInterval+time.Second), c.lastEmittedAt[key])

		// One query emission created two entries; assertion of 4 confirms emission after Poll 1 and Poll 4
		logs.Stop()
		require.Len(t, logs.Received(), 4)
	})

	t.Run("pruneThrottle removes queries absent after EmitInterval throttle state", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logs := loki.NewCollectingHandler()
		defer logs.Stop()
		tableRegistry := NewTableRegistry()
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB: db, StatementsLimit: 100, EntryHandler: logs, TableRegistry: tableRegistry, Logger: util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		startTime := time.Now()
		key := queryDetailsKey{database: database("some_database"), queryID: "abc123"}
		query := fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)
		poll := func(elapsed time.Duration, includeQuery bool) {
			t.Helper()
			c.now = func() time.Time { return startTime.Add(elapsed) }
			rows := sqlmock.NewRows([]string{"queryid", "query", "datname"})
			if includeQuery {
				rows.AddRow("abc123", "SELECT * FROM some_table", "some_database")
			}
			mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(rows)
			require.NoError(t, c.fetchAndAssociate(t.Context()))
		}

		// Poll 1: query is present but no database metadata is available, so both throttle maps contain it
		poll(0, true)
		require.Contains(t, c.lastEmittedAt, key)
		require.Contains(t, c.unvalidated, key)

		// Poll 2: query absent, EmitInterval expired: both entries are pruned
		poll(database_observability.EmitInterval+time.Second, false)
		require.NotContains(t, c.lastEmittedAt, key)
		require.NotContains(t, c.unvalidated, key)
	})

	t.Run("query with mixed validated/unvalidated schemas emits when unvalidated schema becomes available", func(t *testing.T) {
		defer goleak.VerifyNone(t)

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()
		tableRegistry := NewTableRegistry()
		customers := &tableInfo{database: "shop", schema: "public", tableName: "customers"}
		orders := &tableInfo{database: "shop", schema: "reporting", tableName: "orders"}
		tableRegistry.SetTablesForDatabase("shop", []*tableInfo{customers})
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Minute,
			StatementsLimit: 100,
			EntryHandler:    lokiClient,
			TableRegistry:   tableRegistry,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		startTime := time.Now()
		c.now = func() time.Time { return startTime }
		key := queryDetailsKey{database: database("shop"), queryID: "42"}
		query := fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)
		sample := "SELECT * FROM public.customers JOIN reporting.orders ON public.customers.id = reporting.orders.customer_id JOIN pg_catalog.pg_class ON true"
		poll := func() {
			t.Helper()
			mock.ExpectQuery(query).
				WithoutArgs().RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"queryid", "query", "datname"}).
					AddRow("42", sample, "shop"))
			require.NoError(t, c.fetchAndAssociate(t.Context()))
		}

		// Poll 1: the database has metadata for "public.customers", but the query also references another schema, "reporting.orders", and "pg_catalog.pg_class", neither of which is present in tableRegistry
		poll()
		require.Eventually(t, func() bool { return len(lokiClient.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
		require.Equal(t, map[schema]struct{}{"reporting": {}, "pg_catalog": {}}, c.unvalidated[key])
		require.Equal(t, `level="info" queryid="42" datname="shop" tables="[{\"table\":\"public.customers\",\"validated\":true},{\"table\":\"reporting.orders\",\"validated\":false},{\"table\":\"pg_catalog.pg_class\",\"validated\":false}]"`, lokiClient.Received()[1].Line)

		// Poll 2: throttled while both schemas are still missing
		c.now = func() time.Time { return startTime.Add(time.Minute) }
		poll()
		require.Equal(t, startTime, c.lastEmittedAt[key])
		require.Len(t, lokiClient.Received(), 2)

		// Poll 3: "reporting" metadata arrives, but "pg_catalog" does not. The query re-emits because one of its missing schemas appeared
		tableRegistry.SetTablesForDatabase("shop", []*tableInfo{customers, orders})
		readyAt := startTime.Add(2 * time.Minute)
		c.now = func() time.Time { return readyAt }
		poll()
		require.Eventually(t, func() bool { return len(lokiClient.Received()) == 4 }, 5*time.Second, 20*time.Millisecond)
		require.Equal(t, readyAt, c.lastEmittedAt[key])
		require.Equal(t, map[schema]struct{}{"pg_catalog": {}}, c.unvalidated[key])
		require.Equal(t, `level="info" queryid="42" datname="shop" tables="[{\"table\":\"public.customers\",\"validated\":true},{\"table\":\"reporting.orders\",\"validated\":true},{\"table\":\"pg_catalog.pg_class\",\"validated\":false}]"`, lokiClient.Received()[3].Line)

		// Poll 4: nothing changed since the retry, so the throttle holds.
		c.now = func() time.Time { return readyAt.Add(time.Minute) }
		poll()
		require.Equal(t, readyAt, c.lastEmittedAt[key])
		require.Len(t, lokiClient.Received(), 4)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("scan query error preserves throttling", func(t *testing.T) {
		defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logs := loki.NewCollectingHandler()
		defer logs.Stop()
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB: db, StatementsLimit: 100, EntryHandler: logs, Logger: util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		key := queryDetailsKey{database: database("some_database"), queryID: "abc123"}
		startTime := time.Now()
		query := fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)
		c.now = func() time.Time { return startTime }

		// Poll 1: successful scan finds query, emits it, and records it for throttling
		mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(
			sqlmock.NewRows([]string{"queryid", "query", "datname"}).AddRow(
				"abc123", "SELECT * FROM some_table", "some_database",
			),
		)
		require.NoError(t, c.fetchAndAssociate(t.Context()))
		require.Contains(t, c.lastEmittedAt, key)
		require.Equal(t, startTime, c.lastEmittedAt[key])

		// Poll 2: scan fails; nothing is emitted and previous emission time is unchanged
		mock.ExpectQuery(query).WithoutArgs().WillReturnError(fmt.Errorf("query failed"))
		require.Error(t, c.fetchAndAssociate(t.Context()))
		require.Equal(t, startTime, c.lastEmittedAt[key])

		// Poll 3: successful scan finds the same query within EmitInterval, so it stays throttled
		c.now = func() time.Time { return startTime.Add(time.Minute) }
		mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(
			sqlmock.NewRows([]string{"queryid", "query", "datname"}).AddRow(
				"abc123", "SELECT * FROM some_table", "some_database",
			),
		)
		require.NoError(t, c.fetchAndAssociate(t.Context()))

		// One query emission created two entries; assertion of 2 confirms no re-emission occurred during poll 2 and poll 3
		logs.Stop()
		require.Len(t, logs.Received(), 2)
	})

	t.Run("iteration error preserves throttling", func(t *testing.T) {
		defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logs := loki.NewCollectingHandler()
		defer logs.Stop()
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB: db, StatementsLimit: 100, EntryHandler: logs, Logger: util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		key := queryDetailsKey{database: database("some_database"), queryID: "abc123"}
		initialEmissionAt := time.Now()
		c.now = func() time.Time { return initialEmissionAt }
		query := fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)
		rows := func() *sqlmock.Rows {
			return sqlmock.NewRows([]string{"queryid", "query", "datname"}).AddRow(
				"abc123", "SELECT * FROM some_table", "some_database",
			)
		}

		// Poll 1: successful scan finds query, emits it, and records it for throttling
		mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(rows())
		require.NoError(t, c.fetchAndAssociate(t.Context()))
		require.Contains(t, c.lastEmittedAt, key)
		require.Equal(t, initialEmissionAt, c.lastEmittedAt[key])

		// Poll 2: row iteration fails; nothing is emitted and previous emission time is unchanged
		mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(rows().RowError(0, fmt.Errorf("iteration failed")))
		require.Error(t, c.fetchAndAssociate(t.Context()))
		require.Equal(t, initialEmissionAt, c.lastEmittedAt[key])

		// Poll 3: successful scan finds the same query within EmitInterval, so it stays throttled
		mock.ExpectQuery(query).WithoutArgs().RowsWillBeClosed().WillReturnRows(rows())
		require.NoError(t, c.fetchAndAssociate(t.Context()))
		logs.Stop()
		// One query emission created two entries; assertion of 2 confirms no re-emission occurred during poll 2 and poll 3
		require.Len(t, logs.Received(), 2)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestQueryDetails_EscapesQuotedTableName(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	collector, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Second,
		StatementsLimit: 100,
		EntryHandler:    lokiClient,
		TableRegistry:   NewTableRegistry(),
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{"queryid", "query", "datname"}).
			AddRow("abc123", `SELECT * FROM example_schema."orders"`, "some_database"))

	require.NoError(t, collector.Start(t.Context()))
	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 2 }, 5*time.Second, 100*time.Millisecond)
	collector.Stop()
	lokiClient.Stop()
	require.NoError(t, mock.ExpectationsWereMet())

	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
	var tables []database_observability.ParsedTable
	require.NoError(t, json.Unmarshal([]byte(parseLogfmt(t, entries[1].Line)["tables"]), &tables))
	require.Equal(t, []database_observability.ParsedTable{{Table: `example_schema."orders"`}}, tables)
}

func TestQueryDetails_EscapesDatabaseName(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	databaseName := "example\"db\\path\nnext"
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	collector, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Second,
		StatementsLimit: 100,
		EntryHandler:    lokiClient,
		TableRegistry:   NewTableRegistry(),
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{"queryid", "query", "datname"}).
			AddRow("abc123", `SELECT * FROM example_schema."orders"`, databaseName))

	require.NoError(t, collector.Start(t.Context()))
	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 2 }, 5*time.Second, 100*time.Millisecond)
	collector.Stop()
	lokiClient.Stop()
	require.NoError(t, mock.ExpectationsWereMet())

	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
	require.Equal(t, databaseName, parseLogfmt(t, entries[0].Line)["datname"])
	require.Equal(t, databaseName, parseLogfmt(t, entries[1].Line)["datname"])
}

func TestQueryDetails_SQLDriverErrors(t *testing.T) {
	// The goroutine which deletes expired entries runs indefinitely,
	// see https://github.com/hashicorp/golang-lru/blob/v2.0.7/expirable/expirable_lru.go#L79-L80
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	t.Run("recoverable sql error in result set", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Second,
			StatementsLimit: 100,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"queryid", // not enough columns
				}).AddRow(
					"abc123",
				))

		mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"queryid",
					"query",
					"datname",
				}).AddRow(
					"abc123",
					"SELECT * FROM some_table WHERE id = ?",
					"some_database",
				),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE id = ?" datname="some_database"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, lokiEntries[1].Labels)
		require.Equal(t, `level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`, lokiEntries[1].Line)
	})

	t.Run("result set iteration error", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Second,
			StatementsLimit: 100,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"queryid",
					"query",
					"datname",
				}).AddRow(
					"abc123",
					"SELECT * FROM some_table WHERE id = ?",
					"some_database",
				).AddRow(
					"def456",
					"SELECT * FROM another_table WHERE id = ?",
					"another_schema",
				).RowError(1, fmt.Errorf("rs error")), // error on second row
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE id = ?" datname="some_database"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, lokiEntries[1].Labels)
		require.Equal(t, `level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`, lokiEntries[1].Line)
	})

	t.Run("connection error recovery", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Second,
			StatementsLimit: 100,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().WillReturnError(fmt.Errorf("connection error"))

		mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"queryid",
					"query",
					"datname",
				}).AddRow(
					"abc123",
					"SELECT * FROM some_table WHERE id = ?",
					"some_database",
				),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" queryid="abc123" querytext="SELECT * FROM some_table WHERE id = ?" datname="some_database"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, lokiEntries[1].Labels)
		require.Equal(t, `level="info" queryid="abc123" datname="some_database" tables="[{\"table\":\"some_table\",\"validated\":false}]"`, lokiEntries[1].Line)
	})
}

func TestQueryDetails_TokenizeTableNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		sql     string
		want    []string
		wantErr bool
	}{
		{
			name: "simple select",
			sql:  "SELECT * FROM users",
			want: []string{"users"},
		},
		{
			name: "select with join",
			sql:  "SELECT * FROM users u JOIN orders o ON u.id = o.user_id",
			want: []string{"orders", "users"},
		},
		{
			name: "select with schema qualified tables",
			sql:  "SELECT * FROM public.users JOIN sales.orders ON users.id = orders.user_id",
			want: []string{"public.users", "sales.orders"},
		},
		{
			name: "unquoted schema and quoted table",
			sql:  `SELECT * FROM example_schema."orders-dash"`,
			want: []string{`example_schema."orders-dash"`},
		},
		{
			name: "quoted schema and unquoted table",
			sql:  `SELECT * FROM "example_schema".orders_underscore`,
			want: []string{"example_schema.orders_underscore"},
		},
		{
			name: "insert statement",
			sql:  "INSERT INTO users (name, email) VALUES ('John', 'john@example.com')",
			want: []string{"users"},
		},
		{
			name: "update statement",
			sql:  "UPDATE users SET last_login = NOW() WHERE id = 1",
			want: []string{"users"},
		},
		{
			name: "delete statement",
			sql:  "DELETE FROM users WHERE id = 1",
			want: []string{"users"},
		},
		{
			name: "with clause",
			sql: `WITH active_users AS (
				SELECT * FROM users WHERE status = 'active'
			)
			SELECT * FROM active_users au
			JOIN orders o ON o.user_id = au.id`,
			want: []string{"orders", "users"},
		},
		{
			name: "subquery in where clause",
			sql: `SELECT * FROM orders
				WHERE user_id IN (SELECT id FROM users WHERE status = 'active')`,
			want: []string{"orders", "users"},
		},
		{
			name: "multiple schema qualified tables with aliases",
			sql: `SELECT u.name, o.total, p.status
				FROM public.users u
				JOIN sales.orders o ON u.id = o.user_id
				LEFT JOIN shipping.packages p ON o.id = p.order_id`,
			want: []string{"public.users", "sales.orders", "shipping.packages"},
		},
		{
			name: "truncated query with ...",
			sql:  "SELECT * FROM users JOIN orders ON users.id = orders.user_id AND...",
			want: []string{"users", "orders"},
		},
		{
			name: "truncated query with incomplete comment",
			sql:  "SELECT * FROM users JOIN orders ON users.id = orders.user_id /* some comment that gets truncated...",
			want: []string{"users", "orders"},
		},
		{
			name: "truncated query mid-table name",
			sql:  "SELECT * FROM users JOIN ord...",
			want: []string{"users", "ord"},
		},
		{
			name: "truncated query with schema qualified tables",
			sql:  "SELECT * FROM public.users JOIN sales.orders ON users.id = orders.user_id AND...",
			want: []string{"public.users", "sales.orders"},
		},
		{
			name: "query with table.* expression",
			sql:  "SELECT u.*, o.* FROM users u JOIN orders o ON u.id = o.user_id",
			want: []string{"users", "orders"},
		},
		{
			name: "query with type cast",
			sql:  "SELECT u.id, '2024-03-20'::timestamp FROM users u",
			want: []string{"users"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tokenizeTableNames(sqllexer.NewNormalizer(sqllexer.WithCollectTables(true)), tt.sql)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.ElementsMatch(t, got, tt.want)
		})
	}
}

func TestQueryDetails_RemoveComments(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		sql     string
		want    string
		wantErr bool
	}{
		{
			name: "simple select",
			sql:  "SELECT * FROM users",
			want: "SELECT * FROM users",
		},
		{
			name: "inline comment",
			sql:  "SELECT * FROM users -- getting all users",
			want: "SELECT * FROM users",
		},
		{
			name: "block comment",
			sql:  "SELECT * FROM /* important table */ users",
			want: "SELECT * FROM  users",
		},
		{
			name: "multiple comments",
			sql:  "SELECT /* cols */ * FROM users -- table",
			want: "SELECT  * FROM users",
		},
		{
			name: "comment in string literal preserved",
			sql:  "SELECT ' -- not a comment ' FROM users",
			want: "SELECT ' -- not a comment ' FROM users",
		},
		{
			name: "multiline block comment",
			sql:  "SELECT * FROM users /* \n multiline \n comment */ WHERE id = 1",
			want: "SELECT * FROM users  WHERE id = 1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := removeComments(sqllexer.NewNormalizer(sqllexer.WithCollectComments(true)), tt.sql)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestQueryDetails_ExcludeDatabases(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	collector, err := NewQueryDetails(QueryDetailsArguments{
		DB:               db,
		CollectInterval:  time.Second,
		StatementsLimit:  100,
		ExcludeDatabases: []string{"excluded_database"},
		EntryHandler:     lokiClient,
		Logger:           util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)
	require.NotNil(t, collector)

	mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, buildExcludedDatabasesClause([]string{"excluded_database"}), "", 100)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(
			sqlmock.NewRows([]string{
				"queryid",
				"query",
				"datname",
			}).AddRow(
				"def456",
				"SELECT * FROM orders",
				"another_database",
			),
		)

	err = collector.Start(t.Context())
	require.NoError(t, err)

	// Only the another_database should have logs emitted
	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) >= 2 // query_association + query_parsed_table_names_v2
	}, 5*time.Second, 100*time.Millisecond)

	collector.Stop()

	require.Eventually(t, func() bool {
		return collector.Stopped()
	}, 5*time.Second, 100*time.Millisecond)

	require.NoError(t, mock.ExpectationsWereMet())

	// Verify only another_database logs were emitted
	for _, entry := range lokiClient.Received() {
		require.Contains(t, entry.Line, "another_database", "included database should appear in logs")
	}
}

func TestQueryDetails_IncludeDatabasesAndUsers(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	collector, err := NewQueryDetails(QueryDetailsArguments{
		DB:               db,
		CollectInterval:  time.Second,
		StatementsLimit:  100,
		IncludeDatabases: []string{"included_database"},
		IncludeUsers:     []string{"included_user"},
		EntryHandler:     lokiClient,
		Logger:           util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)
	require.NotNil(t, collector)

	expectedDatabasesClause := buildDatabaseFilterClause(nil, []string{"included_database"}, "pg_database.datname")
	expectedUsersClause := buildUserFilterClause(nil, []string{"included_user"}, "pg_get_userbyid(pg_stat_statements.userid)")
	mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, expectedDatabasesClause, expectedUsersClause, 100)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(
			sqlmock.NewRows([]string{
				"queryid",
				"query",
				"datname",
			}).AddRow(
				"def456",
				"SELECT * FROM orders",
				"included_database",
			),
		)

	require.NoError(t, collector.fetchAndAssociate(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestQueryDetails_ExcludeUsers(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	collector, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Second,
		StatementsLimit: 100,
		ExcludeUsers:    []string{"excluded_user"},
		EntryHandler:    lokiClient,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)
	require.NotNil(t, collector)

	expectedExcludedUsersClause := buildExcludedUsersClause([]string{"excluded_user"}, "pg_get_userbyid(pg_stat_statements.userid)")
	mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, expectedExcludedUsersClause, 100)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(
			sqlmock.NewRows([]string{
				"queryid",
				"query",
				"datname",
			}).AddRow(
				"def456",
				"SELECT * FROM orders",
				"another_database",
			),
		)

	err = collector.Start(t.Context())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) >= 2
	}, 5*time.Second, 100*time.Millisecond)

	collector.Stop()

	require.Eventually(t, func() bool {
		return collector.Stopped()
	}, 5*time.Second, 100*time.Millisecond)

	require.NoError(t, mock.ExpectationsWereMet())
}

// TestQueryDetails_QueryAssociation_OnEmitsFingerprint checks that with
// enable_error_logs_processing = true the op stays "query_association" and the
// body carries a query_fingerprint matching fingerprint.Fingerprint.
func TestQueryDetails_QueryAssociation_OnEmitsFingerprint(t *testing.T) {
	if !fingerprint.Supported() {
		t.Skip("query_association fingerprints require SQL fingerprinting, which needs a cgo build")
	}
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:                        db,
		CollectInterval:           200 * time.Millisecond,
		StatementsLimit:           100,
		EntryHandler:              lokiClient,
		EnableErrorLogsProcessing: true,
		Logger:                    util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	const q = "SELECT * FROM users WHERE id = $1"
	fp, err := fingerprint.Fingerprint(q)
	require.NoError(t, err)

	mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{"queryid", "query", "datname"}).
			AddRow("abc123", q, "books_store"))

	require.NoError(t, c.Start(t.Context()))
	defer c.Stop()

	require.Eventually(t, func() bool {
		for _, e := range lokiClient.Received() {
			if e.Labels["op"] == database_observability.OP_QUERY_ASSOCIATION && strings.Contains(e.Line, "query_fingerprint=") {
				return true
			}
		}
		return false
	}, 3*time.Second, 50*time.Millisecond, "fingerprinted query_association op should be emitted")

	c.Stop()
	lokiClient.Stop()

	entries := lokiClient.Received()
	var assoc *loki.Entry
	for i := range entries {
		if entries[i].Labels["op"] == database_observability.OP_QUERY_ASSOCIATION && strings.Contains(entries[i].Line, "query_fingerprint=") {
			assoc = &entries[i]
			break
		}
	}
	require.NotNil(t, assoc, "expected at least one fingerprinted query_association entry")
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, assoc.Labels)
	expectedBody := fmt.Sprintf(`level="info" queryid="abc123" query_fingerprint="%s" querytext=%q datname="books_store"`, fp, q)
	require.Equal(t, expectedBody, assoc.Line)
}

// TestQueryDetails_QueryAssociation_OffOmitsFingerprint confirms that with
// enable_error_logs_processing = false (default) the body carries no
// query_fingerprint field.
func TestQueryDetails_QueryAssociation_OffOmitsFingerprint(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: 200 * time.Millisecond,
		StatementsLimit: 100,
		EntryHandler:    lokiClient,
		Logger:          util.TestAlloyLogger(t).Slog(),
		// EnableErrorLogsProcessing intentionally omitted — defaults to false
	})
	require.NoError(t, err)

	mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{"queryid", "query", "datname"}).
			AddRow("abc123", "SELECT 1", "books_store"))

	require.NoError(t, c.Start(t.Context()))
	defer c.Stop()

	require.Eventually(t, func() bool {
		for _, e := range lokiClient.Received() {
			if e.Labels["op"] == database_observability.OP_QUERY_ASSOCIATION {
				return true
			}
		}
		return false
	}, 3*time.Second, 50*time.Millisecond, "legacy op should be emitted when flag is off")

	c.Stop()
	lokiClient.Stop()

	for _, e := range lokiClient.Received() {
		require.NotContains(t, e.Line, "query_fingerprint=", "no body should carry query_fingerprint when flag is off")
	}
}

// TestQueryDetails_QueryAssociation_EmptyFingerprintFallsBack checks that with
// enable_error_logs_processing = true, a row that yields no fingerprint still
// emits a query_association entry without the query_fingerprint field, plus a
// warning carrying the queryid — rather than dropping the association.
func TestQueryDetails_QueryAssociation_EmptyFingerprintFallsBack(t *testing.T) {
	if !fingerprint.Supported() {
		t.Skip("query_association fingerprints require SQL fingerprinting, which needs a cgo build")
	}
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()

	// Capture logs so we can assert the warning is emitted for the skipped row.
	var logBuf lockedBuffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:                        db,
		CollectInterval:           200 * time.Millisecond,
		StatementsLimit:           100,
		EntryHandler:              lokiClient,
		EnableErrorLogsProcessing: true,
		Logger:                    logger,
	})
	require.NoError(t, err)

	// "empty1" (empty text → no fingerprint) is ordered first so that once the
	// valid row's fingerprinted association appears, empty1 is already processed.
	mock.ExpectQuery(fmt.Sprintf(selectQueriesFromActivity, exclusionClause, "", 100)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{"queryid", "query", "datname"}).
			AddRow("empty1", "", "books_store").
			AddRow("valid1", "SELECT 1", "books_store"))

	require.NoError(t, c.Start(t.Context()))
	defer c.Stop()

	require.Eventually(t, func() bool {
		for _, e := range lokiClient.Received() {
			if e.Labels["op"] == database_observability.OP_QUERY_ASSOCIATION && strings.Contains(e.Line, "query_fingerprint=") {
				return true
			}
		}
		return false
	}, 3*time.Second, 50*time.Millisecond, "valid row should emit a fingerprinted query_association")

	c.Stop()
	lokiClient.Stop()

	received := lokiClient.Received()
	var emptyAssoc *loki.Entry
	for i := range received {
		require.NotContains(t, received[i].Line, `query_fingerprint=""`, "must never emit an empty query_fingerprint")
		if received[i].Labels["op"] == database_observability.OP_QUERY_ASSOCIATION && strings.Contains(received[i].Line, `queryid="empty1"`) {
			emptyAssoc = &received[i]
		}
	}
	require.NotNil(t, emptyAssoc, "empty-fingerprint row should still emit a query_association entry")
	require.NotContains(t, emptyAssoc.Line, "query_fingerprint=", "empty-fingerprint row must omit the query_fingerprint field")

	logs := logBuf.String()
	require.Contains(t, logs, "could not compute query fingerprint")
	require.Contains(t, logs, "queryid=empty1")
}

// lockedBuffer is a concurrency-safe writer for capturing logs emitted from the
// collector's collect goroutine in tests.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
