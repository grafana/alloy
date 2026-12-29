package database_observability

import "time"

// EmissionState records when a query's details were last emitted and which
// schemas were unavailable when its parsed tables were validated.
type EmissionState struct {
	// LastEmittedAt is the wall-clock time at which OP_QUERY_ASSOCIATION was
	// last emitted for a query, used to throttle logging to at most one
	// emission per EmitInterval per query.
	LastEmittedAt time.Time
	// MissingSchemas holds schemas that were unavailable in the table registry
	// when the query's parsed tables were validated.
	MissingSchemas map[string]struct{}
}

// EmissionStateByKey stores one emission record per query in a collector.
type EmissionStateByKey[K comparable] map[K]EmissionState

// PruneExpired removes records whose last emission was at least EmitInterval ago.
func (s EmissionStateByKey[K]) PruneExpired(now time.Time) {
	for key, state := range s {
		if now.Sub(state.LastEmittedAt) >= EmitInterval {
			delete(s, key)
		}
	}
}
