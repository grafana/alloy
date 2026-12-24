package collector

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// queryer is satisfied by both *sql.DB and *sql.Conn, so a collector's
// statements can run against the connection pool or against a connection
// pinned to a database by a prior USE statement.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// IsAzureSQLDatabase reports whether engineEdition, as returned by
// SERVERPROPERTY('EngineEdition'), is Azure SQL Database.
func IsAzureSQLDatabase(engineEdition int) bool {
	return engineEdition == azureSQLDatabaseEngineEdition
}

// queryStoreDatabasesArguments configures queryStoreDatabases.
type queryStoreDatabasesArguments struct {
	DB           *sql.DB
	QueryTimeout time.Duration
	// Discover makes queryStoreDatabases visit every database on the server
	// whose Query Store is readable, instead of the connected database only.
	Discover         bool
	ExcludeDatabases []string
	IncludeDatabases []string
	Logger           *slog.Logger
}

// queryStoreDatabases visits the databases the Query Store collectors read,
// so that each collector reads the same set of databases the same way.
type queryStoreDatabases struct {
	db               *sql.DB
	queryTimeout     time.Duration
	discover         bool
	excludeDatabases []string
	includeDatabases []string
	logger           *slog.Logger

	// skipped holds why each database was skipped on the cycle it was last
	// visited, so that a database's state is only logged when it changes.
	// Only the collector's collect goroutine accesses it.
	skipped map[string]string
}

func newQueryStoreDatabases(args queryStoreDatabasesArguments) *queryStoreDatabases {
	return &queryStoreDatabases{
		db:               args.DB,
		queryTimeout:     queryTimeoutOrDefault(args.QueryTimeout),
		discover:         args.Discover,
		excludeDatabases: args.ExcludeDatabases,
		includeDatabases: args.IncludeDatabases,
		logger:           args.Logger,
		skipped:          map[string]string{},
	}
}

// forEach calls fn once for each database whose Query Store is readable, with
// a queryer whose current database is that database and the target that says
// how to read it.
//
// Without discovery, fn runs on the connection pool for the connected
// database, and an error from fn is returned. include isn't consulted, and
// listed is nil.
//
// With discovery, each database listed by listDatabases is read on its own
// pinned connection. A database that include rejects isn't visited at all: no
// connection is switched to it and its Query Store isn't inspected. A nil
// include visits every listed database. Databases that can't be read are
// skipped, and an error from fn is logged, so that one database can't prevent
// the others from being collected. The cycle only stops, returning an error,
// when no usable connection to the server can be obtained.
//
// listed holds every database listDatabases returned, whether it was visited
// or not, and is nil when the databases couldn't be listed.
func (d *queryStoreDatabases) forEach(ctx context.Context, include func(database string) bool, fn func(ctx context.Context, q queryer, target queryStoreTarget) error) (listed map[string]struct{}, err error) {
	if !d.discover {
		target, ok := checkQueryStoreState(ctx, d.db, d.queryTimeout, d.logger)
		if !ok {
			return nil, nil
		}
		return nil, fn(ctx, d.db, target)
	}

	databases, err := listDatabases(ctx, d.db, d.queryTimeout, d.excludeDatabases, d.includeDatabases)
	if err != nil {
		return nil, fmt.Errorf("failed to list databases: %w", err)
	}

	listed = make(map[string]struct{}, len(databases))
	for _, db := range databases {
		listed[db.name] = struct{}{}
	}
	for name := range d.skipped {
		if _, ok := listed[name]; !ok {
			delete(d.skipped, name)
		}
	}

	for _, db := range databases {
		if include != nil && !include(db.name) {
			continue
		}

		conn, err := openDatabaseConn(ctx, d.db, d.queryTimeout, db)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return listed, ctxErr
			}
			if errors.Is(err, errDatabaseUnreachable) {
				return listed, fmt.Errorf("failed to open connection for database %q: %w", db.name, err)
			}
			d.skip(db.name, "failed to switch database context", "err", err)
			continue
		}

		err = d.visit(ctx, conn, db.name, fn)
		conn.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return listed, ctxErr
		}
		if err != nil {
			d.logger.Error("failed to collect from database", "database", db.name, "err", err)
		}
	}
	return listed, nil
}

// visit resolves how to read the Query Store of the database selected on
// conn and, when it's readable, calls fn for it.
func (d *queryStoreDatabases) visit(ctx context.Context, conn *sql.Conn, database string, fn func(ctx context.Context, q queryer, target queryStoreTarget) error) error {
	target, opts, unreadable, err := resolveQueryStoreTarget(ctx, conn, d.queryTimeout)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		d.skip(database, "Query Store options are unavailable: the login may lack VIEW DATABASE STATE, or the database has no Query Store")
		return nil
	case err != nil:
		d.skip(database, "failed to inspect Query Store state", "err", err)
		return nil
	case unreadable != "":
		d.skip(database, unreadable,
			"actual_state", opts.actualState.String,
			"capture_mode", opts.captureMode.String,
			"readonly_reason", opts.readonlyReason.Int64)
		return nil
	}

	if _, ok := d.skipped[database]; ok {
		d.logger.Info("collecting from database again", "database", database)
		delete(d.skipped, database)
	}
	return fn(ctx, conn, target)
}

// skip records that database was skipped this cycle, and logs it when it
// wasn't skipped for the same reason on the previous cycle.
func (d *queryStoreDatabases) skip(database, reason string, attrs ...any) {
	if d.skipped[database] == reason {
		return
	}
	d.skipped[database] = reason
	d.logger.Info(reason+"; skipping database", append([]any{"database", database}, attrs...)...)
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
// prevent the remaining databases from being collected. Once closed, the
// connection goes back to the pool, and the driver resets its session to the
// login's database before it's used again.
//
// A lost connection on USE is retried once on another connection, as the
// pool may hand out an idle connection that the server has already closed.
// If the retry also draws a closed connection, for example when a server
// restart left several idle connections behind, the cycle stops. Each lost
// connection is discarded from the pool when closed, so the next cycle
// recovers.
func openDatabaseConn(ctx context.Context, pool *sql.DB, queryTimeout time.Duration, db databaseName) (*sql.Conn, error) {
	var lostErr error
	for range 2 {
		var conn *sql.Conn
		err := withQueryTimeout(ctx, queryTimeout, func(queryCtx context.Context) error {
			var err error
			conn, err = pool.Conn(queryCtx)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("%w: failed to acquire database connection: %w", errDatabaseUnreachable, err)
		}

		err = withQueryTimeout(ctx, queryTimeout, func(queryCtx context.Context) error {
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
