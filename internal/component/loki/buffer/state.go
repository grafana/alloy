package buffer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/natefinch/atomic"

	"github.com/grafana/alloy/internal/component/common/logql"
)

const (
	stateFileName = "activations.json"
	stateVersion  = 1

	// stateRetention is how long closed identities and finished replays are
	// kept. Finished replays are needed so later replays can skip entries
	// they already sent.
	stateRetention = 24 * time.Hour
)

// Replay statuses.
const (
	statusPending = "pending"
	statusDone    = "done"
	statusCapped  = "capped"
)

// identityState tracks one activation identity, (selector, from), across
// generations. A generation opens when the identity is active in an applied
// config and closes when the identity is missing from a config or its until
// has passed. Each generation replays once.
type identityState struct {
	Selector   string    `json:"selector"`
	From       time.Time `json:"from"`
	Until      time.Time `json:"until"`
	Generation int       `json:"generation"`
	Open       bool      `json:"open"`
	ClosedAt   time.Time `json:"closed_at,omitzero"`
}

// replayState is the progress of replaying one generation of an identity.
type replayState struct {
	Identity      string                        `json:"identity"`
	Generation    int                           `json:"generation"`
	Selector      string                        `json:"selector"`
	Handoff       time.Time                     `json:"handoff"`
	Status        string                        `json:"status"`
	ReplayedBytes int64                         `json:"replayed_bytes"`
	Partitions    map[string]*partitionProgress `json:"partitions"`

	selector logql.Selector
}

// partitionProgress is where a replay is in one partition. The replay reads
// the segments below Cut, which hold the entries stored before the handoff.
// Cut is -1 if the active segment couldn't be closed at the handoff; the
// replay then closes it when it starts. Segment and Record point at the next
// record to replay.
type partitionProgress struct {
	Lookback time.Duration `json:"lookback"`
	Cut      int           `json:"cut"`
	Segment  int           `json:"segment"`
	Record   int           `json:"record"`
	Done     bool          `json:"done"`
}

func (r *replayState) clone() *replayState {
	out := *r
	out.Partitions = make(map[string]*partitionProgress, len(r.Partitions))
	for k, v := range r.Partitions {
		p := *v
		out.Partitions[k] = &p
	}
	return &out
}

// windowStart returns the oldest timestamp of entries a replay sends from a
// partition. There is no upper bound: the cut already limits a replay to the
// entries stored before the handoff, whatever their timestamps.
func (r *replayState) windowStart(p *partitionProgress) time.Time {
	return r.Handoff.Add(-p.Lookback)
}

type stateData struct {
	Version    int                       `json:"version"`
	Identities map[string]*identityState `json:"identities"`
	Replays    map[string]*replayState   `json:"replays"`
}

// stateStore persists activation identities and replay progress in a JSON
// file so a restart doesn't replay a generation twice.
type stateStore struct {
	path string

	mu   sync.Mutex
	data stateData
}

func newStateStore(path string) *stateStore {
	return &stateStore{
		path: path,
		data: stateData{
			Version:    stateVersion,
			Identities: map[string]*identityState{},
			Replays:    map[string]*replayState{},
		},
	}
}

// loadState reads the state file at path. A missing file is an empty state.
func loadState(path string) (*stateStore, error) {
	s := newStateStore(path)

	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}

	var data stateData
	if err := json.Unmarshal(b, &data); err != nil {
		return s, fmt.Errorf("parse %s: %w", path, err)
	}
	if data.Version != stateVersion {
		return s, fmt.Errorf("unsupported state version %d in %s", data.Version, path)
	}
	if data.Identities == nil {
		data.Identities = map[string]*identityState{}
	}
	if data.Replays == nil {
		data.Replays = map[string]*replayState{}
	}

	for id, r := range data.Replays {
		if err := r.selector.UnmarshalText([]byte(r.Selector)); err != nil {
			// The selector was valid when the replay was created, so this
			// only happens if the LogQL parser changed. Drop the replay.
			delete(data.Replays, id)
		}
		if r.Partitions == nil {
			r.Partitions = map[string]*partitionProgress{}
		}
	}

	s.data = data
	return s, nil
}

func (s *stateStore) saveLocked() error {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	return atomic.WriteFile(s.path, bytes.NewReader(b))
}

func (s *stateStore) save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func identityKey(a ActivationArguments) string {
	return a.From.UTC().Format(time.RFC3339Nano) + " " + selectorString(a.Selector)
}

func replayKey(identity string, generation int) string {
	return fmt.Sprintf("%s #%d", identity, generation)
}

// apply records the activations of a newly applied config. It opens a new
// generation, with handoff now, for every identity that is active and has no
// open generation, and closes the generation of every identity that is
// missing from acts or whose until has passed. Partitions lists the
// partitions a new replay reads from, and cut returns the cut of a partition
// for a new replay, or -1. A nil cut leaves every cut at -1. It reports
// whether a replay was added.
func (s *stateStore) apply(now time.Time, acts []ActivationArguments, partitions []PartitionArguments, cut func(partition string) int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var added bool
	seen := make(map[string]struct{}, len(acts))

	for _, act := range acts {
		key := identityKey(act)
		seen[key] = struct{}{}
		active := now.Before(act.Until)

		id, ok := s.data.Identities[key]
		if !ok {
			id = &identityState{Selector: selectorString(act.Selector), From: act.From}
			s.data.Identities[key] = id
		}
		id.Until = act.Until

		switch {
		case active && !id.Open:
			// A new generation. Extending until on an open generation is a
			// renewal and doesn't replay again.
			id.Generation++
			id.Open = true
			id.ClosedAt = time.Time{}

			r := &replayState{
				Identity:   key,
				Generation: id.Generation,
				Selector:   id.Selector,
				Handoff:    now.UTC(),
				Status:     statusPending,
				Partitions: make(map[string]*partitionProgress, len(partitions)),
				selector:   act.Selector,
			}
			for _, p := range partitions {
				prog := &partitionProgress{Lookback: p.Lookback, Cut: -1}
				if cut != nil {
					prog.Cut = cut(p.Name)
				}
				r.Partitions[p.Name] = prog
			}
			s.data.Replays[replayKey(key, id.Generation)] = r
			added = true

		case !active && id.Open:
			id.Open = false
			id.ClosedAt = now

		case !active && id.ClosedAt.IsZero():
			// First seen after it already ended.
			id.ClosedAt = now
		}
	}

	for key, id := range s.data.Identities {
		if _, ok := seen[key]; ok {
			continue
		}
		if id.Open {
			id.Open = false
			id.ClosedAt = now
		}
	}

	s.gcLocked(now, seen)
	return added, s.saveLocked()
}

// gcLocked forgets closed identities that are no longer configured and
// finished replays once they are older than stateRetention.
func (s *stateStore) gcLocked(now time.Time, configured map[string]struct{}) {
	for key, id := range s.data.Identities {
		if _, ok := configured[key]; ok {
			continue
		}
		if !id.Open && now.Sub(id.ClosedAt) > stateRetention {
			delete(s.data.Identities, key)
		}
	}
	for key, r := range s.data.Replays {
		if r.Status != statusPending && now.Sub(r.Handoff) > stateRetention {
			delete(s.data.Replays, key)
		}
	}
}

// pending returns the keys of unfinished replays, oldest handoff first.
func (s *stateStore) pending() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	keys := make([]string, 0)
	for k, r := range s.data.Replays {
		if r.Status == statusPending {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		return s.data.Replays[a].compare(s.data.Replays[b], a, b)
	})
	return keys
}

func (r *replayState) compare(o *replayState, key, otherKey string) int {
	if c := r.Handoff.Compare(o.Handoff); c != 0 {
		return c
	}
	switch {
	case key < otherKey:
		return -1
	case key > otherKey:
		return 1
	}
	return 0
}

// replay returns a copy of the replay with key.
func (s *stateStore) replay(key string) (*replayState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.data.Replays[key]
	if !ok {
		return nil, false
	}
	return r.clone(), true
}

// earlier returns copies of the replays that ran before the replay with key.
func (s *stateStore) earlier(key string) []*replayState {
	s.mu.Lock()
	defer s.mu.Unlock()

	r, ok := s.data.Replays[key]
	if !ok {
		return nil
	}
	var out []*replayState
	for _, k := range slices.Sorted(maps.Keys(s.data.Replays)) {
		o := s.data.Replays[k]
		if k != key && o.compare(r, k, key) < 0 {
			out = append(out, o.clone())
		}
	}
	return out
}

// update stores r as the progress of the replay with key, unless the replay
// was removed in the meantime. It writes the state file when persist is set.
func (s *stateStore) update(key string, r *replayState, persist bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Replays[key]; !ok {
		return nil
	}
	s.data.Replays[key] = r.clone()
	if !persist {
		return nil
	}
	return s.saveLocked()
}
