package collector

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// Query Store actual_state_desc values the collectors can read from.
const (
	queryStoreStateReadWrite = "READ_WRITE"
	// queryStoreStateReadCaptureSecondary is reported on a readable secondary
	// replica when Query Store for secondary replicas is active: the replica's
	// executions are sent to the primary's Query Store and replicated back.
	queryStoreStateReadCaptureSecondary = "READ_CAPTURE_SECONDARY"
	queryStoreStateReadOnly             = "READ_ONLY"
)

// Replica roles as reported by sys.query_store_replicas.role_type. Azure SQL
// Database reports role 3 with replica_name "Geo Secondary" and records a
// geo-secondary's executions under it, although the sys.query_store_replicas
// reference page labels 3 as Geo-Primary and 4 as Geo-Secondary. Role 4 is
// "Geo HA Secondary", a high-availability replica of a geo-secondary.
const (
	replicaRolePrimary      = 1
	replicaRoleSecondary    = 2
	replicaRoleGeoSecondary = 3
)

// Azure SQL Database Hyperscale replica roles as reported by
// sys.dm_hs_database_replicas.replica_role. These differ from the Query Store
// role_type values above.
const (
	hyperscaleRolePrimary      = 0
	hyperscaleRoleHASecondary  = 1
	hyperscaleRoleGeoForwarder = 2
)

const hyperscaleEdition = "Hyperscale"

// Azure SQL Database service tiers, as reported by DATABASEPROPERTYEX(...,
// 'Edition'), grouped by whether a database or geo-secondary in that tier has
// readable high-availability replicas.
var (
	azureEditionsWithoutReadableHAReplicas = []string{"Basic", "Standard", "GeneralPurpose"}
	azureEditionsWithReadableHAReplicas    = []string{"Premium", "BusinessCritical"}
)

type queryStoreMode int

const (
	// queryStoreModePrimary reads the executions recorded by the primary role.
	queryStoreModePrimary queryStoreMode = iota + 1
	// queryStoreModeSecondary reads the executions recorded by the connected
	// secondary replica's role.
	queryStoreModeSecondary
	// queryStoreModePlanCache reads the connected read-only replica's plan
	// cache, because its Query Store only holds the primary's executions.
	queryStoreModePlanCache
)

func (m queryStoreMode) String() string {
	switch m {
	case queryStoreModePrimary:
		return "query_store_primary"
	case queryStoreModeSecondary:
		return "query_store_secondary"
	case queryStoreModePlanCache:
		return "plan_cache"
	default:
		return "unknown"
	}
}

// queryStoreReadonlyReasonSecondary is the sys.database_query_store_options
// readonly_reason bit set when the database is a secondary replica.
const queryStoreReadonlyReasonSecondary = 8

// queryStoreTarget describes where the collectors read Query Store data from on
// the connected database.
type queryStoreTarget struct {
	database string
	// databaseID is the DB_ID() of database, which the server-wide plan cache
	// views identify a plan's database by.
	databaseID int
	mode       queryStoreMode
	// roleType is the sys.query_store_replicas role_type whose executions the
	// connected server recorded.
	roleType int
	// replicaRolesSupported reports whether Query Store tags runtime statistics
	// with the replica role that recorded them.
	replicaRolesSupported bool
	// cloudDBInternalQueriesColumnSupported reports whether
	// sys.query_store_query has the is_clouddb_internal_query column, which
	// marks the queries Azure SQL runs for its own services.
	cloudDBInternalQueriesColumnSupported bool
}

// queryStoreOptions is the row selectQueryStoreState returns for the
// connected database.
type queryStoreOptions struct {
	database                              sql.NullString
	databaseID                            sql.NullInt64
	actualState                           sql.NullString
	captureMode                           sql.NullString
	readonlyReason                        sql.NullInt64
	replicaRolesSupported                 bool
	cloudDBInternalQueriesColumnSupported bool
}

// usable reports whether the Query Store state alone allows the collectors to
// read the connected server's executions: from Query Store when it's READ_WRITE
// or READ_CAPTURE_SECONDARY, or from the plan cache when Query Store is
// read-only because the database is a secondary replica. resolveQueryStoreTarget
// additionally requires READ_CAPTURE_SECONDARY to be reported on a read-only
// database.
func (o queryStoreOptions) usable() bool {
	switch normalizedQueryStoreState(o.actualState.String) {
	case queryStoreStateReadWrite, queryStoreStateReadCaptureSecondary:
		return true
	case queryStoreStateReadOnly:
		return o.readonlyReason.Int64&queryStoreReadonlyReasonSecondary != 0
	default:
		return false
	}
}

// normalizedQueryStoreState returns actualState in the form of the
// queryStoreState* constants.
func normalizedQueryStoreState(actualState string) string {
	return strings.ToUpper(strings.TrimSpace(actualState))
}

// queryStoreState runs selectQueryStoreState against q and returns the row as
// queryStoreOptions.
func queryStoreState(ctx context.Context, q queryer, queryTimeout time.Duration) (queryStoreOptions, error) {
	var o queryStoreOptions
	err := withQueryTimeout(ctx, queryTimeout, func(queryCtx context.Context) error {
		return q.QueryRowContext(queryCtx, selectQueryStoreState).
			Scan(&o.database, &o.databaseID, &o.actualState, &o.captureMode, &o.readonlyReason, &o.replicaRolesSupported, &o.cloudDBInternalQueriesColumnSupported)
	})
	return o, err
}

// checkQueryStoreState reports whether Query Store is readable on the connected
// database and how to read it. It mirrors the preflight used by query_metrics
// so the other Query Store collectors skip cleanly when it's unavailable.
func checkQueryStoreState(ctx context.Context, db *sql.DB, queryTimeout time.Duration, logger *slog.Logger) (queryStoreTarget, bool) {
	target, opts, unreadable, err := resolveQueryStoreTarget(ctx, db, queryTimeout)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		logger.Warn("Query Store options are unavailable: the login may lack VIEW DATABASE STATE, or the connected database has no Query Store")
	case err != nil:
		logger.Warn("failed to inspect Query Store state; skipping collection", "err", err)
	case unreadable != "":
		logger.Warn(unreadable+"; skipping collection",
			"actual_state", opts.actualState.String,
			"capture_mode", opts.captureMode.String,
			"readonly_reason", opts.readonlyReason.Int64)
	default:
		return target, true
	}
	return queryStoreTarget{}, false
}

// resolveQueryStoreTarget reports how the collectors read the connected
// server's executions on the database selected on q. When they can't, it
// returns a non-empty unreadable describing why. It's the single definition of
// "readable" shared by the collectors' preflight in checkQueryStoreState and
// the health check, so both report the same outcome. opts is returned for
// logging.
func resolveQueryStoreTarget(ctx context.Context, q queryer, queryTimeout time.Duration) (target queryStoreTarget, opts queryStoreOptions, unreadable string, err error) {
	opts, err = queryStoreState(ctx, q, queryTimeout)
	if err != nil {
		return queryStoreTarget{}, opts, "", err
	}
	if !opts.usable() {
		return queryStoreTarget{}, opts, "Query Store is not readable", nil
	}

	switch normalizedQueryStoreState(opts.actualState.String) {
	case queryStoreStateReadWrite:
		return queryStoreTarget{
			database:                              opts.database.String,
			databaseID:                            int(opts.databaseID.Int64),
			mode:                                  queryStoreModePrimary,
			roleType:                              replicaRolePrimary,
			replicaRolesSupported:                 opts.replicaRolesSupported,
			cloudDBInternalQueriesColumnSupported: opts.cloudDBInternalQueriesColumnSupported,
		}, opts, "", nil
	case queryStoreStateReadCaptureSecondary:
		roleType, readOnly, err := secondaryReplicaRole(ctx, q, queryTimeout)
		if err != nil {
			return queryStoreTarget{}, opts, "", fmt.Errorf("identify the secondary replica role: %w", err)
		}
		if !readOnly {
			return queryStoreTarget{}, opts, "Query Store reports a secondary replica state on a writable database", nil
		}
		if roleType == 0 {
			// The role can't be identified outside Azure SQL Database or on a
			// Hyperscale named replica, so the replica's own plan cache is read
			// instead.
			return queryStoreTarget{database: opts.database.String, databaseID: int(opts.databaseID.Int64), mode: queryStoreModePlanCache}, opts, "", nil
		}
		return queryStoreTarget{
			database:                              opts.database.String,
			databaseID:                            int(opts.databaseID.Int64),
			mode:                                  queryStoreModeSecondary,
			roleType:                              roleType,
			replicaRolesSupported:                 opts.replicaRolesSupported,
			cloudDBInternalQueriesColumnSupported: opts.cloudDBInternalQueriesColumnSupported,
		}, opts, "", nil
	case queryStoreStateReadOnly:
		// usable only accepts READ_ONLY on a secondary replica.
		return queryStoreTarget{database: opts.database.String, databaseID: int(opts.databaseID.Int64), mode: queryStoreModePlanCache}, opts, "", nil
	}
	return queryStoreTarget{}, opts, "Query Store is not readable", nil
}

// secondaryReplicaRole reports whether the connected database is read-only and,
// if so, its sys.query_store_replicas role_type, or 0 when the role can't be
// identified. Only Azure SQL Database roles are identified. The availability
// group views aren't used because some read-only replicas, such as Amazon RDS
// for SQL Server read replicas, report themselves as the primary of their own
// availability group.
//
// Outside Hyperscale, the role depends on the service tier:
//   - Basic, Standard and General Purpose have no readable high-availability
//     replicas, so a read-only database is a geo-secondary, identified by a
//     geo-replication link in the SECONDARY role.
//   - On Premium and Business Critical, a read-only database without such a
//     link is a high-availability read replica of the primary. With the link,
//     it's either a geo-secondary or one of the geo-secondary's own
//     high-availability replicas, which are read-only too and record under a
//     different Query Store role; the two can't be told apart, so it returns 0.
//   - Any other tier returns 0.
//
// Hyperscale roles are read from sys.dm_hs_database_replicas instead, because
// a Hyperscale named replica has no geo-replication link yet records its
// executions under its own Query Store role, which can't be resolved to a
// role_type. Named replicas, and high-availability replicas of a named replica
// or a geo-secondary, return 0.
func secondaryReplicaRole(ctx context.Context, q queryer, queryTimeout time.Duration) (roleType int, readOnly bool, err error) {
	var engineEdition int
	var updateability, edition sql.NullString
	err = withQueryTimeout(ctx, queryTimeout, func(queryCtx context.Context) error {
		return q.QueryRowContext(queryCtx, selectDatabaseReplicaProperties).Scan(&engineEdition, &updateability, &edition)
	})
	if err != nil {
		return 0, false, err
	}
	if !strings.EqualFold(updateability.String, "READ_ONLY") {
		return 0, false, nil
	}
	if engineEdition != azureSQLDatabaseEngineEdition {
		return 0, true, nil
	}
	tier := normalizedAzureEdition(edition.String)
	if strings.EqualFold(tier, hyperscaleEdition) {
		roleType, err = hyperscaleReplicaRole(ctx, q, queryTimeout)
		return roleType, true, err
	}

	readableHAReplicas := containsFold(azureEditionsWithReadableHAReplicas, tier)
	if !readableHAReplicas && !containsFold(azureEditionsWithoutReadableHAReplicas, tier) {
		return 0, true, nil
	}

	var geoSecondaryLinks int
	err = withQueryTimeout(ctx, queryTimeout, func(queryCtx context.Context) error {
		return q.QueryRowContext(queryCtx, selectGeoSecondaryLinks).Scan(&geoSecondaryLinks)
	})
	if err != nil {
		return 0, true, err
	}

	switch {
	case readableHAReplicas && geoSecondaryLinks > 0:
		return 0, true, nil
	case readableHAReplicas:
		return replicaRoleSecondary, true, nil
	case geoSecondaryLinks > 0:
		return replicaRoleGeoSecondary, true, nil
	default:
		return 0, true, nil
	}
}

// normalizedAzureEdition returns edition without spaces, so a service tier
// matches whether it's reported as GeneralPurpose, as Azure SQL Database
// returns it, or as General Purpose, as the DATABASEPROPERTYEX reference
// documents it.
func normalizedAzureEdition(edition string) string {
	return strings.ReplaceAll(edition, " ", "")
}

// containsFold reports whether values contains s, ignoring case.
func containsFold(values []string, s string) bool {
	return slices.ContainsFunc(values, func(v string) bool { return strings.EqualFold(v, s) })
}

// hyperscaleReplicaRole returns the sys.query_store_replicas role_type of the
// connected Hyperscale replica, or 0 when it's neither a high-availability
// replica of the primary nor a geo-secondary.
func hyperscaleReplicaRole(ctx context.Context, q queryer, queryTimeout time.Duration) (int, error) {
	var role int
	var parentRole sql.NullInt64
	err := withQueryTimeout(ctx, queryTimeout, func(queryCtx context.Context) error {
		return q.QueryRowContext(queryCtx, selectHyperscaleReplicaRole).Scan(&role, &parentRole)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	switch {
	case role == hyperscaleRoleHASecondary && parentRole.Valid && parentRole.Int64 == hyperscaleRolePrimary:
		return replicaRoleSecondary, nil
	case role == hyperscaleRoleGeoForwarder:
		return replicaRoleGeoSecondary, nil
	default:
		return 0, nil
	}
}
