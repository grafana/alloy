package collector

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/runtime/logging"
)

const (
	SchemaDetailsCollector = "schema_details"
)

type SchemaDetailsArguments struct {
	DB               *sql.DB
	CollectInterval  time.Duration
	QueryTimeout     time.Duration
	ExcludeSchemas   []string
	IncludeSchemas   []string
	ExcludeDatabases []string
	IncludeDatabases []string
	EntryHandler     loki.EntryHandler

	Logger *slog.Logger
}

type SchemaDetails struct {
	dbConnection     *sql.DB
	collectInterval  time.Duration
	queryTimeout     time.Duration
	excludeSchemas   []string
	includeSchemas   []string
	excludeDatabases []string
	includeDatabases []string
	entryHandler     loki.EntryHandler
	tableRegistry    *TableRegistry

	// lastEmittedAt records the wall-clock time at which OP_CREATE_STATEMENT
	// was last emitted for a table. The outer key is the database name and
	// the inner key is "schema.table". Used to throttle logging to at most
	// one per EmitInterval per table.
	lastEmittedAt map[string]map[string]time.Time

	// now allows overriding time.Now() in tests
	now func() time.Time

	logger  *slog.Logger
	running *atomic.Bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

type tableInfo struct {
	database     string
	schema       string
	tableName    string
	tableType    string
	b64TableSpec string
}

// TableRegistry is a source-of-truth cache of databases, schemas, and tables
// reported by INFORMATION_SCHEMA.TABLES.
type TableRegistry struct {
	mu     sync.RWMutex
	tables map[string]map[string]map[string]struct{}
}

func NewTableRegistry() *TableRegistry {
	return &TableRegistry{
		tables: make(map[string]map[string]map[string]struct{}),
	}
}

// SetTablesForDatabase atomically replaces all known tables for a database.
func (tr *TableRegistry) SetTablesForDatabase(database string, tablesInfo []*tableInfo) {
	schemas := make(map[string]map[string]struct{})
	for _, info := range tablesInfo {
		if schemas[info.schema] == nil {
			schemas[info.schema] = make(map[string]struct{})
		}
		schemas[info.schema][info.tableName] = struct{}{}
	}

	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.tables[database] = schemas
}

// HasDatabase reports whether tables have been collected for a database.
// A database with no tables is still considered collected.
func (tr *TableRegistry) HasDatabase(database string) bool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()

	_, ok := tr.tables[database]
	return ok
}

// HasSchema reports whether tables have been collected for a schema in a database.
// An empty schema is used for unqualified table names and is present when the database is known.
func (tr *TableRegistry) HasSchema(database, schema string) bool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()

	schemas, ok := tr.tables[database]
	if !ok {
		return false
	}
	if schema == "" {
		return true
	}
	_, ok = resolveUniqueName(schemas, schema)
	return ok
}

// PruneDatabases removes databases that are no longer returned by discovery.
func (tr *TableRegistry) PruneDatabases(discovered map[string]struct{}) {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	for database := range tr.tables {
		if _, ok := discovered[database]; !ok {
			delete(tr.tables, database)
		}
	}
}

// IsValid resolves a parsed table name against the database's known tables.
// Unqualified names are checked across schemas because Query Store does not
// expose the originating user's default schema.
func (tr *TableRegistry) IsValid(database, parsedTableName string) (string, bool) {
	schemaName, tableName, qualified, ok := parseSQLServerTableIdentifier(parsedTableName)
	if !ok {
		return parsedTableName, false
	}

	tr.mu.RLock()
	defer tr.mu.RUnlock()

	schemas, ok := tr.tables[database]
	if !ok {
		return parsedTableName, false
	}
	if qualified {
		resolvedSchema, ok := resolveUniqueName(schemas, schemaName)
		if !ok {
			return parsedTableName, false
		}
		resolvedTable, ok := resolveUniqueName(schemas[resolvedSchema], tableName)
		if !ok {
			return parsedTableName, false
		}
		return resolvedSchema + "." + resolvedTable, true
	}

	for _, tables := range schemas {
		if _, ok := tables[tableName]; ok {
			return tableName, true
		}
	}

	var resolved string
	for _, tables := range schemas {
		for candidate := range tables {
			if !strings.EqualFold(candidate, tableName) {
				continue
			}
			if resolved != "" && resolved != candidate {
				return parsedTableName, false
			}
			resolved = candidate
		}
	}
	if resolved == "" {
		return parsedTableName, false
	}
	return resolved, true
}

func parseSQLServerTableIdentifier(name string) (schemaName, tableName string, qualified, ok bool) {
	if name == "" {
		return "", "", false, false
	}

	var parts []string
	for i := 0; i < len(name); {
		if len(parts) == 2 {
			return "", "", false, false
		}

		part, next, valid := scanSQLServerIdentifierPart(name, i)
		if !valid || part == "" {
			return "", "", false, false
		}
		parts = append(parts, part)
		if next == len(name) {
			break
		}
		if name[next] != '.' || next+1 == len(name) {
			return "", "", false, false
		}
		i = next + 1
	}

	switch len(parts) {
	case 1:
		return "", parts[0], false, true
	case 2:
		return parts[0], parts[1], true, true
	default:
		return "", "", false, false
	}
}

func scanSQLServerIdentifierPart(name string, start int) (part string, next int, ok bool) {
	if start >= len(name) {
		return "", start, false
	}

	if name[start] == '[' || name[start] == '"' {
		closing := byte(']')
		if name[start] == '"' {
			closing = '"'
		}

		var b strings.Builder
		for i := start + 1; i < len(name); i++ {
			if name[i] == closing {
				if i+1 < len(name) && name[i+1] == closing {
					b.WriteByte(closing)
					i++
					continue
				}
				return b.String(), i + 1, true
			}
			b.WriteByte(name[i])
		}
		return "", len(name), false
	}

	end := start
	for end < len(name) && name[end] != '.' {
		if name[end] == '[' || name[end] == ']' || name[end] == '"' {
			return "", end, false
		}
		end++
	}
	return name[start:end], end, end > start
}

func resolveUniqueName[V any](values map[string]V, requested string) (string, bool) {
	if _, ok := values[requested]; ok {
		return requested, true
	}

	resolved := ""
	for candidate := range values {
		if !strings.EqualFold(candidate, requested) {
			continue
		}
		if resolved != "" {
			return "", false
		}
		resolved = candidate
	}
	return resolved, resolved != ""
}

type tableSpec struct {
	Columns     []columnSpec `json:"columns"`
	Indexes     []indexSpec  `json:"indexes,omitempty"`
	ForeignKeys []foreignKey `json:"foreign_keys,omitempty"`
}

type columnSpec struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	NotNull       bool   `json:"not_null,omitempty"`
	AutoIncrement bool   `json:"auto_increment,omitempty"`
	PrimaryKey    bool   `json:"primary_key,omitempty"`
	DefaultValue  string `json:"default_value,omitempty"`
}

type indexSpec struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Columns     []string `json:"columns"`
	Expressions []string `json:"expressions,omitempty"`
	Unique      bool     `json:"unique"`
	Nullable    bool     `json:"nullable"`
}

type foreignKey struct {
	Name                 string `json:"name"`
	ColumnName           string `json:"column_name"`
	ReferencedTableName  string `json:"referenced_table_name"`
	ReferencedColumnName string `json:"referenced_column_name"`
}

func NewSchemaDetails(args SchemaDetailsArguments) (*SchemaDetails, error) {
	c := &SchemaDetails{
		dbConnection:     args.DB,
		collectInterval:  args.CollectInterval,
		queryTimeout:     queryTimeoutOrDefault(args.QueryTimeout),
		excludeSchemas:   args.ExcludeSchemas,
		includeSchemas:   args.IncludeSchemas,
		excludeDatabases: args.ExcludeDatabases,
		includeDatabases: args.IncludeDatabases,
		entryHandler:     args.EntryHandler,
		tableRegistry:    NewTableRegistry(),
		lastEmittedAt:    map[string]map[string]time.Time{},
		now:              time.Now,
		logger:           args.Logger.With("collector", SchemaDetailsCollector),
		running:          &atomic.Bool{},
	}

	return c, nil
}

func (c *SchemaDetails) Name() string {
	return SchemaDetailsCollector
}

func (c *SchemaDetails) GetTableRegistry() *TableRegistry {
	return c.tableRegistry
}

func (c *SchemaDetails) Start(ctx context.Context) error {
	c.logger.Debug("collector started")

	c.running.Store(true)
	ctx, cancel := context.WithCancel(ctx)
	c.ctx = ctx
	c.cancel = cancel

	c.wg.Go(func() {
		defer c.running.Store(false)

		ticker := time.NewTicker(c.collectInterval)
		defer ticker.Stop()

		for {
			if err := c.extractSchema(c.ctx); err != nil && c.ctx.Err() == nil {
				c.logger.Error("collector error", "err", err)
			}

			select {
			case <-c.ctx.Done():
				return
			case <-ticker.C:
				// continue loop
			}
		}
	})

	return nil
}

func (c *SchemaDetails) Stopped() bool {
	return !c.running.Load()
}

func (c *SchemaDetails) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
}

// databaseName holds the raw name plus its server-quoted identifier form,
// which is safe to splice directly into a USE statement
type databaseName struct {
	name   string
	quoted string
}

func (c *SchemaDetails) extractSchema(ctx context.Context) error {
	databases, err := c.listDatabases(ctx)
	if err != nil {
		return fmt.Errorf("failed to list databases: %w", err)
	}

	now := c.now()
	discovered := make(map[string]struct{}, len(databases))
	for _, db := range databases {
		discovered[db.name] = struct{}{}
	}

	if len(databases) == 0 {
		c.logger.Info("no databases detected")
	}

	var cycleErr error
	for _, db := range databases {
		conn, err := c.openDatabaseConn(ctx, db)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if errors.Is(err, errDatabaseUnreachable) {
				cycleErr = fmt.Errorf("failed to open connection for database %q: %w", db.name, err)
				break
			}
			c.logger.Error("failed to switch database context, skipping", "database", db.name, "err", err)
			continue
		}

		schema, err := c.collectDatabaseSchema(ctx, conn, db.name, now)
		conn.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			c.logger.Error("failed to extract schema for database", "database", db.name, "err", err)
		}

		if err := c.emitDatabaseSchema(ctx, db.name, schema, now); err != nil {
			return err
		}
	}

	// Drop throttle entries only for databases that discovery no longer
	// returns (dropped, access revoked, newly excluded). Per-table cleanup
	// within a still-present database is handled by emitDatabaseSchema
	// and is gated on a clean scan so a transient failure does not evict
	// state that would defeat EmitInterval on the next successful cycle.
	for db := range c.lastEmittedAt {
		if _, ok := discovered[db]; !ok {
			delete(c.lastEmittedAt, db)
		}
	}
	c.tableRegistry.PruneDatabases(discovered)

	return cycleErr
}

// isConnectionLost reports whether conn can no longer be used after err.
func isConnectionLost(conn *sql.Conn, err error) bool {
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) {
		return true
	}

	// go-mssqldb can mark the session invalid while returning the original
	// error. Check that state without issuing another query.
	rawErr := conn.Raw(func(raw any) error {
		if validator, ok := raw.(driver.Validator); ok && !validator.IsValid() {
			return driver.ErrBadConn
		}
		return nil
	})
	return errors.Is(rawErr, driver.ErrBadConn) || errors.Is(rawErr, sql.ErrConnDone)
}

// errDatabaseUnreachable marks a failure to obtain a usable connection to the
// server. Every remaining database in the cycle would fail the same way, so
// the cycle stops instead of logging one error per database.
var errDatabaseUnreachable = errors.New("no usable database connection")

// openDatabaseConn returns a connection whose session is switched to db, which
// the caller must close. A connection serves a single database: USE mutates
// session state, and a connection lost while reading one database must not
// prevent the remaining databases from being collected.
//
// A lost connection on USE is retried once on another connection, as the
// pool may hand out an idle connection that the server has already closed.
// If the retry also draws a closed connection, for example when a server
// restart left several idle connections behind, the cycle stops. Each lost
// connection is discarded from the pool when closed, so the next cycle
// recovers.
func (c *SchemaDetails) openDatabaseConn(ctx context.Context, db databaseName) (*sql.Conn, error) {
	var lostErr error
	for range 2 {
		var conn *sql.Conn
		err := withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
			var err error
			conn, err = c.dbConnection.Conn(queryCtx)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("%w: failed to acquire database connection: %w", errDatabaseUnreachable, err)
		}

		err = withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
			_, err := conn.ExecContext(queryCtx, fmt.Sprintf(useDatabaseTemplate, db.quoted))
			return err
		})
		if err == nil {
			return conn, nil
		}

		lost := isConnectionLost(conn, err)
		conn.Close()
		if !lost {
			return nil, err
		}
		lostErr = err
	}
	return nil, fmt.Errorf("%w: connection lost while switching database context: %w", errDatabaseUnreachable, lostErr)
}

func (c *SchemaDetails) listDatabases(ctx context.Context) ([]databaseName, error) {
	return listDatabases(ctx, c.dbConnection, c.queryTimeout, c.excludeDatabases, c.includeDatabases)
}

// listDatabases lists the non-excluded, accessible, online databases on the
// instance. It's shared by SchemaDetails and HealthCheck so both iterate
// databases the same way.
func listDatabases(ctx context.Context, db *sql.DB, queryTimeout time.Duration, excludeDatabases, includeDatabases []string) ([]databaseName, error) {
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	query := fmt.Sprintf(selectDatabasesTemplate, buildDatabaseFilterClause(excludeDatabases, includeDatabases, "name")) // #nosec G201 -- filter values are quote-escaped before interpolation
	var databases []databaseName
	err := withQueryTimeout(ctx, queryTimeout, func(queryCtx context.Context) error {
		rs, err := db.QueryContext(queryCtx, query)
		if err != nil {
			return err
		}
		defer rs.Close()

		for rs.Next() {
			var name, quoted string
			if err := rs.Scan(&name, &quoted); err != nil {
				return fmt.Errorf("failed to scan database row: %w", err)
			}
			databases = append(databases, databaseName{name: name, quoted: quoted})
		}
		if err := rs.Err(); err != nil {
			return fmt.Errorf("failed to iterate over databases result set: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return databases, nil
}

// databaseSchema is what one cycle read from a database, held in memory until
// the database's connection is released and it can be sent to Loki.
type databaseSchema struct {
	// tables lists the tables read from INFORMATION_SCHEMA.TABLES, in query
	// order. Tables whose metadata was fetched this cycle carry b64TableSpec.
	tables []*tableInfo
	// tablesListed is false when the tables scan stopped early. A partial
	// list is not written to the registry and must not prune throttle state,
	// as that would evict tables that were simply not observed this cycle.
	tablesListed bool
	// tablesWithSpecs holds the tables that carry b64TableSpec, grouped by
	// schema in the order their metadata was fetched.
	tablesWithSpecs []*tableInfo
}

// collectDatabaseSchema runs the tables discovery and per-schema bulk
// metadata queries in the current database of conn. A complete tables list
// is recorded in the registry before the metadata queries run, but nothing
// is sent to Loki, so a slow pipeline cannot keep a result set open or eat
// into a statement's query timeout.
//
// When the connection is lost or ctx is cancelled, it returns what was read
// so far along with the error, and the remaining schemas are left for the
// next cycle.
func (c *SchemaDetails) collectDatabaseSchema(ctx context.Context, conn *sql.Conn, dbName string, now time.Time) (databaseSchema, error) {
	tables, tablesListed, err := c.listTables(ctx, conn, dbName)
	result := databaseSchema{tables: tables, tablesListed: tablesListed}
	if tablesListed {
		c.tableRegistry.SetTablesForDatabase(dbName, tables)
	}
	if err != nil {
		return result, err
	}

	if len(tables) == 0 {
		c.logger.Info("no tables detected from INFORMATION_SCHEMA.TABLES", "database", dbName)
		return result, nil
	}

	// Compute the due set: tables that have never emitted OP_CREATE_STATEMENT
	// or whose last emission is older than EmitInterval.
	// Group by schema to preserve the iteration order from the tables-list query.
	dueBySchema := map[string][]*tableInfo{}
	dueSchemas := []string{}
	for _, t := range tables {
		if inner := c.lastEmittedAt[dbName]; inner != nil {
			if last, ok := inner[schemaTableKey(t.schema, t.tableName)]; ok && now.Sub(last) < database_observability.EmitInterval {
				continue
			}
		}
		if _, exists := dueBySchema[t.schema]; !exists {
			dueSchemas = append(dueSchemas, t.schema)
		}
		dueBySchema[t.schema] = append(dueBySchema[t.schema], t)
	}

	for _, schema := range dueSchemas {
		dueTables := dueBySchema[schema]
		tableNames := make([]string, 0, len(dueTables))
		for _, t := range dueTables {
			tableNames = append(tableNames, t.tableName)
		}

		specs, err := c.fetchSchemaSpecs(ctx, conn, schema, tableNames)
		if err != nil {
			if ctx.Err() != nil || isConnectionLost(conn, err) {
				return result, fmt.Errorf("failed to fetch schema specs for schema %q: %w", schema, err)
			}
			c.logger.Error("failed to fetch schema specs", "database", dbName, "schema", schema, "err", err)
			continue
		}

		for _, table := range dueTables {
			spec, ok := specs[table.tableName]
			if !ok {
				// This might happen if a table is dropped between the tables query and the metadata queries.
				c.logger.Warn("no bulk metadata rows for table", "database", table.database, "schema", table.schema, "table", table.tableName)
				continue
			}

			b64Spec, err := encodeTableSpec(spec)
			if err != nil {
				c.logger.Error("failed to marshal table spec", "database", table.database, "schema", table.schema, "table", table.tableName, "err", err)
				continue
			}
			table.b64TableSpec = b64Spec
			result.tablesWithSpecs = append(result.tablesWithSpecs, table)
		}
	}

	return result, nil
}

// listTables reads the tables of the current database of conn. The returned
// bool is false when a row could not be scanned, so the list is partial.
func (c *SchemaDetails) listTables(ctx context.Context, conn *sql.Conn, dbName string) ([]*tableInfo, bool, error) {
	query := fmt.Sprintf(selectTablesTemplate, buildSchemaFilterClause(c.excludeSchemas, c.includeSchemas, "TABLE_SCHEMA"))
	tables := []*tableInfo{}
	complete := true

	err := withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
		rs, err := conn.QueryContext(queryCtx, query)
		if err != nil {
			return fmt.Errorf("failed to query tables: %w", err)
		}
		defer rs.Close()

		for rs.Next() {
			var database, schema, tableName, tableType string
			if err := rs.Scan(&database, &schema, &tableName, &tableType); err != nil {
				c.logger.Error("failed to scan tables", "database", dbName, "err", err)
				complete = false
				break
			}
			tables = append(tables, &tableInfo{
				database:  database,
				schema:    schema,
				tableName: tableName,
				tableType: tableType,
			})
		}

		if err := rs.Err(); err != nil {
			return fmt.Errorf("failed to iterate over tables result set: %w", err)
		}
		return nil
	})
	if err != nil {
		return tables, false, err
	}
	return tables, complete, nil
}

// emitDatabaseSchema sends what collectDatabaseSchema read to Loki and records
// the sent tables in the throttle state. It must run after the database's
// connection is released. It returns an error only when ctx is cancelled,
// and stops sending once it is.
//
// Stale throttle entries for dbName are pruned only when the tables scan
// completed cleanly: a partial view would evict entries for tables that
// were simply not observed this cycle.
func (c *SchemaDetails) emitDatabaseSchema(ctx context.Context, dbName string, schema databaseSchema, now time.Time) error {
	for _, table := range schema.tables {
		if err := c.sendEntry(ctx, database_observability.BuildLokiEntry(
			logging.LevelInfo,
			database_observability.OP_TABLE_DETECTION,
			fmt.Sprintf(`database=%q schema=%q table=%q`, table.database, table.schema, table.tableName),
		)); err != nil {
			return err
		}
	}

	for _, table := range schema.tablesWithSpecs {
		if err := c.sendEntry(ctx, database_observability.BuildLokiEntry(
			logging.LevelInfo,
			database_observability.OP_CREATE_STATEMENT,
			fmt.Sprintf(
				`database=%q schema=%q table=%q table_spec=%q`,
				table.database, table.schema, table.tableName, table.b64TableSpec,
			),
		)); err != nil {
			return err
		}
		if c.lastEmittedAt[dbName] == nil {
			c.lastEmittedAt[dbName] = map[string]time.Time{}
		}
		c.lastEmittedAt[dbName][schemaTableKey(table.schema, table.tableName)] = now
	}

	if schema.tablesListed {
		c.pruneDatabaseThrottle(dbName, schema.tables)
	}
	return nil
}

// sendEntry forwards entry to Loki, giving up when ctx is cancelled so that a
// stalled pipeline cannot block the collector from stopping. The upfront
// check matters because select picks randomly when the pipeline is also
// ready, which would let entries through after cancellation.
func (c *SchemaDetails) sendEntry(ctx context.Context, entry loki.Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.entryHandler.Chan() <- entry:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pruneDatabaseThrottle removes entries in c.lastEmittedAt[dbName] whose
// schema.table key is not present in the given tables. If the resulting
// inner map is empty, the outer entry is also deleted. Must only be called
// after a complete scan of the database's tables.
func (c *SchemaDetails) pruneDatabaseThrottle(dbName string, tables []*tableInfo) {
	if _, ok := c.lastEmittedAt[dbName]; !ok {
		return
	}

	currentKeys := make(map[string]struct{}, len(tables))
	for _, t := range tables {
		currentKeys[schemaTableKey(t.schema, t.tableName)] = struct{}{}
	}
	for k := range c.lastEmittedAt[dbName] {
		if _, ok := currentKeys[k]; !ok {
			delete(c.lastEmittedAt[dbName], k)
		}
	}
	if len(c.lastEmittedAt[dbName]) == 0 {
		delete(c.lastEmittedAt, dbName)
	}
}

// encodeTableSpec serializes a tableSpec to base64-encoded JSON.
func encodeTableSpec(spec *tableSpec) (string, error) {
	jsonSpec, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(jsonSpec), nil
}

// fetchSchemaSpecs runs three queries scoped to (schema, tableNames) to fetch
// columns, indexes and foreign keys for the given tables in bulk and groups
// the rows by table name. The returned map is keyed by table name; tables
// with no rows in any of the three result sets are absent. conn must be a
// connection whose current database contains the target schema.
func (c *SchemaDetails) fetchSchemaSpecs(ctx context.Context, conn *sql.Conn, schema string, tableNames []string) (map[string]*tableSpec, error) {
	specs := map[string]*tableSpec{}
	if len(tableNames) == 0 {
		return specs, nil
	}

	specOf := func(name string) *tableSpec {
		s, ok := specs[name]
		if !ok {
			s = &tableSpec{Columns: []columnSpec{}}
			specs[name] = s
		}
		return s
	}

	err := withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
		colRS, err := conn.QueryContext(queryCtx, fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause(tableNames)), schema)
		if err != nil {
			return fmt.Errorf("failed to query schema columns: %w", err)
		}
		defer colRS.Close()

		for colRS.Next() {
			var tableName, columnName, columnType string
			var isNullable, isIdentity, isPrimaryKey bool
			var defaultValue sql.NullString
			if err := colRS.Scan(&tableName, &columnName, &columnType, &isNullable, &isIdentity, &defaultValue, &isPrimaryKey); err != nil {
				return fmt.Errorf("failed to scan schema columns: %w", err)
			}

			defaultVal := ""
			if defaultValue.Valid {
				defaultVal = defaultValue.String
			}

			spec := specOf(tableName)
			spec.Columns = append(spec.Columns, columnSpec{
				Name:          columnName,
				Type:          columnType,
				NotNull:       !isNullable,
				AutoIncrement: isIdentity,
				PrimaryKey:    isPrimaryKey,
				DefaultValue:  defaultVal,
			})
		}

		if err := colRS.Err(); err != nil {
			return fmt.Errorf("failed to iterate over schema columns result set: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Track the table whose last appended index we may merge into. When the
	// table changes we always treat the next index row as a new index, even if
	// the index name happens to match.
	var lastTable string
	err = withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
		idxRS, err := conn.QueryContext(queryCtx, fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause(tableNames)), schema)
		if err != nil {
			return fmt.Errorf("failed to query schema indexes: %w", err)
		}
		defer idxRS.Close()

		for idxRS.Next() {
			var tableName, indexName, columnName, indexType string
			var seqInIndex int
			var isUnique, isNullable bool
			if err := idxRS.Scan(&tableName, &indexName, &seqInIndex, &columnName, &indexType, &isUnique, &isNullable); err != nil {
				return fmt.Errorf("failed to scan schema indexes: %w", err)
			}

			spec := specOf(tableName)

			// Append column to the last index if it's the same as the previous one
			// within the same table (i.e. multi-column index).
			if tableName == lastTable {
				if nIndexes := len(spec.Indexes); nIndexes > 0 && spec.Indexes[nIndexes-1].Name == indexName {
					lastIndex := &spec.Indexes[nIndexes-1]
					if len(lastIndex.Columns) != seqInIndex-1 {
						c.logger.Error("unexpected index ordinal position", "schema", schema, "table", tableName, "index", indexName, "seq", seqInIndex, "len_columns", len(lastIndex.Columns))
						continue
					}
					lastIndex.Columns = append(lastIndex.Columns, columnName)
					lastIndex.Nullable = lastIndex.Nullable || isNullable
					continue
				}
			}

			spec.Indexes = append(spec.Indexes, indexSpec{
				Name:     indexName,
				Type:     indexType,
				Unique:   isUnique,
				Nullable: isNullable,
				Columns:  []string{columnName},
			})
			lastTable = tableName
		}

		if err := idxRS.Err(); err != nil {
			return fmt.Errorf("failed to iterate over schema indexes result set: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	err = withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
		fkRS, err := conn.QueryContext(queryCtx, fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause(tableNames)), schema)
		if err != nil {
			return fmt.Errorf("failed to query schema foreign keys: %w", err)
		}
		defer fkRS.Close()

		for fkRS.Next() {
			var tableName, constraintName, columnName, referencedTableName, referencedColumnName string
			if err := fkRS.Scan(&tableName, &constraintName, &columnName, &referencedTableName, &referencedColumnName); err != nil {
				return fmt.Errorf("failed to scan schema foreign keys: %w", err)
			}

			spec := specOf(tableName)
			spec.ForeignKeys = append(spec.ForeignKeys, foreignKey{
				Name:                 constraintName,
				ColumnName:           columnName,
				ReferencedTableName:  referencedTableName,
				ReferencedColumnName: referencedColumnName,
			})
		}

		if err := fkRS.Err(); err != nil {
			return fmt.Errorf("failed to iterate over schema foreign keys result set: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return specs, nil
}

func schemaTableKey(schema, table string) string {
	return fmt.Sprintf("[%s].[%s]", schema, table)
}
