package buffer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

	// stateRetention is how long finished replays, and closed identities
	// that left the config, are kept. Finished replays are needed so later
	// replays can skip entries they already sent.
	stateRetention = 24 * time.Hour

	// seriesGrace is how long the metrics of an activation stay after it
	// leaves the config, so the last scrape still sees their final values.
	seriesGrace = 5 * time.Minute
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
	ID         string    `json:"id,omitempty"`
	Generation int       `json:"generation"`
	Open       bool      `json:"open"`
	ClosedAt   time.Time `json:"closed_at,omitzero"`
	// RemovedAt is when the identity was last missing from an applied
	// config. It is zero while the identity is configured.
	RemovedAt time.Time `json:"removed_at,omitzero"`
}

func (id *identityState) label(key string) string {
	return activationLabel(id.ID, key)
}

func (id *identityState) shown(now time.Time) bool {
	return id.RemovedAt.IsZero() || now.Sub(id.RemovedAt) < seriesGrace
}

// replayState is the progress of replaying one generation of an identity.
type replayState struct {
	Identity      string                        `json:"identity"`
	Generation    int                           `json:"generation"`
	Selector      string                        `json:"selector"`
	ID            string                        `json:"id,omitempty"`
	From          time.Time                     `json:"from,omitzero"`
	Handoff       time.Time                     `json:"handoff"`
	Status        string                        `json:"status"`
	ReplayedBytes int64                         `json:"replayed_bytes"`
	Partitions    map[string]*partitionProgress `json:"partitions"`

	// Forward counts the entries forwarded for the generation, by partition.
	// The forwarder owns it; the replay never changes it.
	Forward map[string]*forwardStats `json:"forward,omitempty"`

	selector logql.Selector
}

// partitionProgress is where a replay is in one partition. The replay reads
// the segments below Cut, which hold the entries stored before the handoff.
// Cut is -1 if the active segment couldn't be closed at the handoff; the
// replay then closes it when it starts. Segment and Record point at the next
// record to replay.
//
// ReplayedEntries counts the entries sent from the partition.
// CoverageStart is the earliest time from which the partition still held
// everything it captured when the replay read it, and never earlier than the
// window start. Incarnation is the incarnation of the partition at the
// handoff. Offset is the number of entries of Record already sent when
// the replay stopped in the middle of it. Capped is set once the replay
// reached replay_max_bytes in this partition. Once counting what it didn't
// send started, Counted is set and CountSegment and CountRecord point at the
// next record to count. Lost counts matching entries that weren't sent, by
// reason.
type partitionProgress struct {
	Lookback        time.Duration    `json:"lookback"`
	Cut             int              `json:"cut"`
	Segment         int              `json:"segment"`
	Record          int              `json:"record"`
	Done            bool             `json:"done"`
	ReplayedEntries int64            `json:"replayed_entries,omitempty"`
	CoverageStart   time.Time        `json:"coverage_start,omitzero"`
	Capped          bool             `json:"capped,omitempty"`
	Offset          int              `json:"offset,omitempty"`
	Counted         bool             `json:"counted,omitempty"`
	CountSegment    int              `json:"count_segment,omitempty"`
	CountRecord     int              `json:"count_record,omitempty"`
	Incarnation     int64            `json:"incarnation,omitempty"`
	Lost            map[string]int64 `json:"lost,omitempty"`
}

type forwardStats struct {
	Entries int64            `json:"entries,omitempty"`
	Lost    map[string]int64 `json:"lost,omitempty"`
}

// partitionMeta describes what a partition still holds. Everything the
// partition captured after both times is still on disk, unless writing it
// failed.
type partitionMeta struct {
	// CreatedAt is when the partition started capturing.
	CreatedAt time.Time `json:"created_at"`
	// EvictedThrough is the newest write time of the segments removed so
	// far.
	EvictedThrough time.Time `json:"evicted_through,omitzero"`
	// Incarnation tells a partition apart from earlier ones of the same
	// name, whose segment numbers it reuses.
	Incarnation int64 `json:"incarnation,omitempty"`
}

func (m partitionMeta) equal(o partitionMeta) bool {
	return m.CreatedAt.Equal(o.CreatedAt) && m.EvictedThrough.Equal(o.EvictedThrough) && m.Incarnation == o.Incarnation
}

func (r *replayState) clone() *replayState {
	out := *r
	out.Partitions = make(map[string]*partitionProgress, len(r.Partitions))
	for k, v := range r.Partitions {
		p := *v
		p.Lost = maps.Clone(v.Lost)
		out.Partitions[k] = &p
	}
	out.Forward = cloneForward(r.Forward)
	return &out
}

func cloneForward(in map[string]*forwardStats) map[string]*forwardStats {
	if in == nil {
		return nil
	}
	out := make(map[string]*forwardStats, len(in))
	for k, v := range in {
		f := *v
		f.Lost = maps.Clone(v.Lost)
		out[k] = &f
	}
	return out
}

func (r *replayState) label() string {
	return activationLabel(r.ID, r.Identity)
}

// activationLabel names an activation in metrics: its id, or a hash of its
// identity when it has none.
func activationLabel(id, identity string) string {
	if id != "" {
		return id
	}
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:8])
}

// windowStart returns the oldest timestamp of entries a replay sends from a
// partition: the lookback before the activation's from time, or before the
// handoff if that was earlier. There is no upper bound: the cut already
// limits a replay to the entries stored before the handoff, whatever their
// timestamps.
func (r *replayState) windowStart(p *partitionProgress) time.Time {
	start := r.Handoff
	if !r.From.IsZero() && r.From.Before(start) {
		start = r.From
	}
	return start.Add(-p.Lookback)
}

func (r *replayState) forward(partition string) *forwardStats {
	if r.Forward == nil {
		r.Forward = map[string]*forwardStats{}
	}
	f, ok := r.Forward[partition]
	if !ok {
		f = &forwardStats{}
		r.Forward[partition] = f
	}
	return f
}

type archivedCounts struct {
	Replayed  int64            `json:"replayed,omitempty"`
	Forwarded int64            `json:"forwarded,omitempty"`
	Lost      map[string]int64 `json:"lost,omitempty"`
}

type stateData struct {
	Version    int                       `json:"version"`
	Identities map[string]*identityState `json:"identities"`
	Replays    map[string]*replayState   `json:"replays"`
	Partitions map[string]*partitionMeta `json:"partitions,omitempty"`

	// Archived holds the counts of forgotten replays, by activation label
	// and partition, so the counters of a shown activation don't go down.
	Archived map[string]map[string]*archivedCounts `json:"archived,omitempty"`

	UncleanRestarts int64 `json:"unclean_restarts,omitempty"`

	// Incarnations is the last incarnation given to a partition.
	Incarnations int64 `json:"incarnations,omitempty"`
}

// stateStore persists activation identities and replay progress in a JSON
// file so a restart doesn't replay a generation twice.
type stateStore struct {
	path string

	mu   sync.Mutex
	data stateData
	// latest maps the label of an activation to its newest replay.
	latest map[string]string
	// dirty is set when data changed since it was last written.
	dirty bool
	// configured holds the partitions of the last applied config. Reports
	// leave out the others.
	configured map[string]struct{}

	// fileMu serializes writes of the state file. seq numbers snapshots,
	// and written is the newest one on disk.
	fileMu  sync.Mutex
	seq     uint64
	written uint64
}

func newStateStore(path string) *stateStore {
	return &stateStore{
		path: path,
		data: stateData{
			Version:    stateVersion,
			Identities: map[string]*identityState{},
			Replays:    map[string]*replayState{},
			Partitions: map[string]*partitionMeta{},
			Archived:   map[string]map[string]*archivedCounts{},
		},
		latest: map[string]string{},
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
	if data.Partitions == nil {
		data.Partitions = map[string]*partitionMeta{}
	}
	if data.Archived == nil {
		data.Archived = map[string]map[string]*archivedCounts{}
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
	s.indexLocked()
	return s, nil
}

// snapshotLocked encodes the state for write. s.mu must be held; write must
// be called without it, so writing the file doesn't block other callers.
func (s *stateStore) snapshotLocked() ([]byte, uint64, error) {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return nil, 0, err
	}
	s.seq++
	s.dirty = false
	return b, s.seq, nil
}

// write writes a snapshot, unless a later one was written already.
func (s *stateStore) write(b []byte, seq uint64) error {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if seq <= s.written {
		return nil
	}
	if err := atomic.WriteFile(s.path, bytes.NewReader(b)); err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
		return err
	}
	s.written = seq
	return nil
}

func (s *stateStore) save() error {
	s.mu.Lock()
	b, seq, err := s.snapshotLocked()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.write(b, seq)
}

func (s *stateStore) saveIfDirty() error {
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	b, seq, err := s.snapshotLocked()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.write(b, seq)
}

func (s *stateStore) indexLocked() {
	clear(s.latest)
	for k, r := range s.data.Replays {
		lbl := r.label()
		if cur, ok := s.latest[lbl]; !ok || s.data.Replays[cur].compare(r, cur, k) < 0 {
			s.latest[lbl] = k
		}
	}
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
		if id.Open && !now.Before(id.Until) {
			// Forwarding stopped at the old until, so a config that extends
			// it starts a new generation, whose replay sends what was stored
			// since.
			id.Open = false
			id.ClosedAt = id.Until
		}
		id.Until = act.Until
		id.ID = act.ID
		id.RemovedAt = time.Time{}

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
				ID:         act.ID,
				From:       act.From.UTC(),
				Handoff:    now.UTC(),
				Status:     statusPending,
				Partitions: make(map[string]*partitionProgress, len(partitions)),
				selector:   act.Selector,
			}
			for _, p := range partitions {
				if act.Partitions != nil && !slices.Contains(act.Partitions, p.Name) {
					continue
				}
				prog := &partitionProgress{Lookback: p.Lookback, Cut: -1}
				if m, ok := s.data.Partitions[p.Name]; ok {
					prog.Incarnation = m.Incarnation
				}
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

		// The id can change while the generation stays open. Forwarded
		// entries then carry the new id, so count them under it too.
		if r, ok := s.data.Replays[replayKey(key, id.Generation)]; ok && id.Open {
			r.ID = act.ID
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
		if id.RemovedAt.IsZero() {
			id.RemovedAt = now
		}
	}

	s.configured = make(map[string]struct{}, len(partitions))
	for _, p := range partitions {
		s.configured[p.Name] = struct{}{}
	}
	s.gcLocked(now, seen)
	s.indexLocked()
	s.dirty = true
	b, seq, err := s.snapshotLocked()
	s.mu.Unlock()
	if err != nil {
		return added, err
	}
	return added, s.write(b, seq)
}

// gcLocked forgets finished replays older than stateRetention, and identities
// that left the config at least seriesGrace ago, closed more than
// stateRetention ago and have no pending replay. The counts of a forgotten
// replay move to Archived while its activation is shown, and the archive of
// an activation no longer shown is dropped.
func (s *stateStore) gcLocked(now time.Time, configured map[string]struct{}) {
	shown := s.shownLocked(now)

	pending := map[string]bool{}
	for _, r := range s.data.Replays {
		if r.Status == statusPending {
			pending[r.Identity] = true
		}
	}
	for key, id := range s.data.Identities {
		if _, ok := configured[key]; ok || id.Open || pending[key] || id.shown(now) {
			continue
		}
		if now.Sub(id.ClosedAt) > stateRetention {
			delete(s.data.Identities, key)
		}
	}

	for key, r := range s.data.Replays {
		if r.Status == statusPending || now.Sub(r.Handoff) <= stateRetention {
			continue
		}
		// Forwarded entries are still counted on the open generation.
		if id, ok := s.data.Identities[r.Identity]; ok && id.Open && id.Generation == r.Generation {
			continue
		}
		if lbl := r.label(); shown[lbl] {
			s.archiveLocked(lbl, r)
		}
		delete(s.data.Replays, key)
	}
	for lbl := range s.data.Archived {
		if !shown[lbl] {
			delete(s.data.Archived, lbl)
		}
	}
}

func (s *stateStore) shownLocked(now time.Time) map[string]bool {
	shown := map[string]bool{}
	for key, id := range s.data.Identities {
		if id.shown(now) {
			shown[id.label(key)] = true
		}
	}
	return shown
}

func (s *stateStore) archiveLocked(label string, r *replayState) {
	a, ok := s.data.Archived[label]
	if !ok {
		a = map[string]*archivedCounts{}
		s.data.Archived[label] = a
	}
	add := func(partition string, replayed, forwarded int64, lost map[string]int64) {
		c, ok := a[partition]
		if !ok {
			c = &archivedCounts{}
			a[partition] = c
		}
		c.Replayed += replayed
		c.Forwarded += forwarded
		if len(lost) > 0 && c.Lost == nil {
			c.Lost = map[string]int64{}
		}
		addCounts(c.Lost, lost)
	}
	for name, prog := range r.Partitions {
		add(name, prog.ReplayedEntries, 0, prog.Lost)
	}
	for name, f := range r.Forward {
		add(name, 0, f.Entries, f.Lost)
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

// capped reports whether the replay with key reached replay_max_bytes.
func (s *stateStore) capped(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.data.Replays[key]
	if !ok {
		return false
	}
	for _, prog := range r.Partitions {
		if prog.Capped {
			return true
		}
	}
	return false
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
// was removed in the meantime. It keeps the id and the forwarding counts of
// the stored replay, which can change while the replay runs, and refreshes
// r.ID from the stored replay. It writes the state file when persist is set.
func (s *stateStore) update(key string, r *replayState, persist bool) error {
	s.mu.Lock()
	prev, ok := s.data.Replays[key]
	if !ok {
		s.mu.Unlock()
		return nil
	}
	next := r.clone()
	next.ID = prev.ID
	next.Forward = prev.Forward
	r.ID = prev.ID
	s.data.Replays[key] = next
	s.dirty = true
	if !persist {
		s.mu.Unlock()
		return nil
	}
	b, seq, err := s.snapshotLocked()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.write(b, seq)
}

func (s *stateStore) addForwarded(label, partition string, n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.latestLocked(label); r != nil {
		r.forward(partition).Entries += n
		s.dirty = true
	}
}

func (s *stateStore) addForwardLost(label, partition, reason string, n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.latestLocked(label); r != nil {
		f := r.forward(partition)
		if f.Lost == nil {
			f.Lost = map[string]int64{}
		}
		f.Lost[reason] += n
		s.dirty = true
	}
}

func (s *stateStore) latestLocked(label string) *replayState {
	key, ok := s.latest[label]
	if !ok {
		return nil
	}
	return s.data.Replays[key]
}

func (s *stateStore) noteUncleanRestart() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.UncleanRestarts++
	s.dirty = true
}

func (s *stateStore) partitionMeta(name string) (partitionMeta, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.data.Partitions[name]
	if !ok {
		return partitionMeta{}, false
	}
	return *m, true
}

// createPartitionMeta stores m as the meta of a new partition, with a new
// incarnation, and returns it.
func (s *stateStore) createPartitionMeta(name string, m partitionMeta) partitionMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Incarnations++
	m.Incarnation = s.data.Incarnations
	s.data.Partitions[name] = &m
	s.dirty = true
	return m
}

// sameIncarnation reports whether progress recorded for incarnation got of
// a partition applies to its current incarnation cur. Progress saved before
// incarnations were recorded has none, and applies.
func sameIncarnation(got, cur int64) bool {
	return got == 0 || got == cur
}

// updatePartitionMeta stores m for a partition that already has meta. It
// does nothing otherwise, so it can't bring back the meta of a removed
// partition.
func (s *stateStore) updatePartitionMeta(name string, m partitionMeta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.data.Partitions[name]
	if !ok || cur.equal(m) {
		return
	}
	s.data.Partitions[name] = &m
	s.dirty = true
}

func (s *stateStore) retainPartitionMeta(names map[string]struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.data.Partitions {
		if _, ok := names[name]; !ok {
			delete(s.data.Partitions, name)
			s.dirty = true
		}
	}
}

func (s *stateStore) deletePartitionMeta(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Partitions[name]; ok {
		delete(s.data.Partitions, name)
		s.dirty = true
	}
}

// activationReport is what the metrics show for one activation label,
// summed over its generations.
type activationReport struct {
	label string
	// done is set once the newest generation's replay finished or stopped
	// at replay_max_bytes.
	done       bool
	partitions map[string]*partitionReport
}

type partitionReport struct {
	replayed  int64
	forwarded int64
	lost      map[string]int64
	// coverage is zero until the newest generation's replay reached the
	// partition, and once that replay is forgotten.
	coverage time.Time
}

func (a *activationReport) partition(name string) *partitionReport {
	p, ok := a.partitions[name]
	if !ok {
		p = &partitionReport{lost: map[string]int64{}}
		a.partitions[name] = p
	}
	return p
}

// reports returns the activations whose metrics are shown: those still in
// the config, and those that left it less than seriesGrace ago. It also
// returns the number of unclean restarts.
func (s *stateStore) reports(now time.Time) ([]activationReport, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	shown := s.shownLocked(now)
	byLabel := map[string][]*replayState{}
	for _, r := range s.data.Replays {
		if lbl := r.label(); shown[lbl] {
			byLabel[lbl] = append(byLabel[lbl], r)
		}
	}

	out := make([]activationReport, 0, len(shown))
	for _, lbl := range slices.Sorted(maps.Keys(shown)) {
		archived, ok := s.data.Archived[lbl]
		if !ok && len(byLabel[lbl]) == 0 {
			continue
		}
		// Only finished replays are archived, so without a remaining replay
		// the activation is done.
		rep := activationReport{label: lbl, done: true, partitions: map[string]*partitionReport{}}
		for name, a := range archived {
			p := rep.partition(name)
			p.replayed += a.Replayed
			p.forwarded += a.Forwarded
			addCounts(p.lost, a.Lost)
		}
		for _, r := range byLabel[lbl] {
			for name, prog := range r.Partitions {
				p := rep.partition(name)
				p.replayed += prog.ReplayedEntries
				addCounts(p.lost, prog.Lost)
			}
			for name, f := range r.Forward {
				p := rep.partition(name)
				p.forwarded += f.Entries
				addCounts(p.lost, f.Lost)
			}
		}
		if newest := s.latestLocked(lbl); newest != nil {
			rep.done = newest.Status != statusPending
			for name, prog := range newest.Partitions {
				rep.partition(name).coverage = prog.CoverageStart
			}
		}
		for name := range rep.partitions {
			if _, ok := s.configured[name]; !ok {
				delete(rep.partitions, name)
			}
		}
		out = append(out, rep)
	}
	return out, s.data.UncleanRestarts
}

func addCounts(dst, src map[string]int64) {
	for k, v := range src {
		dst[k] += v
	}
}
