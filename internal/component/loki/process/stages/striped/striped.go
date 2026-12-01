// Package striped provides per-stream state for stateful stages, such as cri
// and multiline, sharded into independently locked stripes. A stream is a set
// of log labels, identified by its fingerprint.
// Stateful stages are hard to get right with concurrent and retried calls,
// so prefer stateless stages where possible.
package striped

import (
	"sync"

	"github.com/prometheus/common/model"
	"go.uber.org/atomic"
)

const (
	// stripeCount is the number of independently locked stripes.
	stripeCount = 16
	// maxPreallocPerStripe caps how many streams each stripe pre-allocates room for.
	maxPreallocPerStripe = 3000
)

// State holds one value per stream. It is safe for concurrent use.
type State[V any] struct {
	// size is only exact while every stripe lock is held. Other readers treat
	// it as a hint.
	size atomic.Int64
	// flushing keeps concurrent FlushIfAtLeast callers from all queueing on
	// the stripe locks.
	flushing atomic.Bool

	stripes [stripeCount]stripe[V]
}

type stripe[V any] struct {
	mu   sync.Mutex
	data map[model.Fingerprint]slot[V]
}

type slot[V any] struct {
	// inFlight is the number of transactions in progress that have changed the stream.
	// Flushes skip the stream while it is above zero.
	inFlight int32
	value    V
}

// New returns a State with room for about expected streams. The hint is often
// user supplied, so what is pre-allocated is capped. The stripe maps grow on
// demand, so more streams still work, they just pay for the growth.
func New[V any](expected int) *State[V] {
	perStripe := min(expected/stripeCount+1, maxPreallocPerStripe)

	s := &State[V]{}
	for i := range s.stripes {
		s.stripes[i].data = make(map[model.Fingerprint]slot[V], perStripe)
	}
	return s
}

// ComputeOp tells Compute what to do with a stream after fn returns.
type ComputeOp int

const (
	// OpNone leaves the stream as it is. If it held nothing, nothing is stored.
	OpNone ComputeOp = iota
	// OpUpdate stores the returned value.
	OpUpdate
	// OpDelete removes the stream.
	OpDelete
)

// FlushIf removes and returns every stream for which fn returns true. Streams
// changed by a Tx in progress are skipped. It locks one stripe at a time, so
// it does not see a consistent view of all streams.
func (s *State[V]) FlushIf(fn func(V) bool) []V {
	var out []V
	for i := range s.stripes {
		st := &s.stripes[i]
		st.mu.Lock()
		for fp, sl := range st.data {
			if sl.inFlight > 0 || !fn(sl.value) {
				continue
			}
			delete(st.data, fp)
			s.size.Add(-1)
			out = append(out, sl.value)
		}
		st.mu.Unlock()
	}
	return out
}

// FlushIfAtLeast removes and returns every stream not changed by a Tx in
// progress, when at least n are held. Only one caller flushes at a time,
// others return nil instead of waiting for the stripe locks.
func (s *State[V]) FlushIfAtLeast(n int) []V {
	if int(s.size.Load()) < n || !s.flushing.CompareAndSwap(false, true) {
		return nil
	}
	defer s.flushing.Store(false)

	s.lockAll()
	defer s.unlockAll()

	// Another caller may have flushed while this one waited for the stripe
	// locks, so check the exact size now that everything is held.
	if int(s.size.Load()) < n {
		return nil
	}

	var out []V
	for i := range s.stripes {
		st := &s.stripes[i]
		for fp, sl := range st.data {
			if sl.inFlight > 0 {
				continue
			}
			delete(st.data, fp)
			s.size.Add(-1)
			out = append(out, sl.value)
		}
	}
	return out
}

// FlushAll removes and returns every stream. It must not be called while a Tx
// is in progress.
func (s *State[V]) FlushAll() []V {
	s.lockAll()
	defer s.unlockAll()

	out := make([]V, 0, int(s.size.Load()))
	for i := range s.stripes {
		for _, sl := range s.stripes[i].data {
			out = append(out, sl.value)
		}
		clear(s.stripes[i].data)
	}
	s.size.Store(0)
	return out
}

func (s *State[V]) stripe(fp model.Fingerprint) *stripe[V] {
	return &s.stripes[fp&(stripeCount-1)]
}

func (s *State[V]) lockAll() {
	for i := range s.stripes {
		s.stripes[i].mu.Lock()
	}
}

func (s *State[V]) unlockAll() {
	for i := len(s.stripes) - 1; i >= 0; i-- {
		s.stripes[i].mu.Unlock()
	}
}

// Tx records the changes State, so they can be rolled back if
// the call fails. While a Tx is in progress, flushes skip the streams it has
// changed, so they cannot deliver what the Tx might still roll back. A Tx must
// be ended with Commit or Rollback, and is used by one call at a time.
//
// Txs assume that only one call changes a stream at a time. If two do, a
// Rollback can overwrite the other's changes.
//
// Rollback restores the values streams had before the Tx first changed them.
// Values must therefore not be modified in place once stored, or the restored
// values will see those modifications.
type Tx[V any] struct {
	s *State[V]

	// The first stream the Tx changes is kept out of undo, so a Tx that
	// changes a single stream does not allocate.
	hasFirst bool
	firstFP  model.Fingerprint
	first    undoSlot[V]

	undo map[model.Fingerprint]undoSlot[V]
}

type undoSlot[V any] struct {
	value   V
	existed bool
}

// Begin starts a Tx on s.
func (s *State[V]) Begin() Tx[V] {
	return Tx[V]{s: s}
}

// Compute runs fn under the stream's lock. fn gets what the stream holds and
// whether it holds anything, and returns a value and what to do with it. If fn
// changes the stream, Compute records what it held before.
func (tx *Tx[V]) Compute(fp model.Fingerprint, fn func(held V, ok bool) (V, ComputeOp)) {
	st := tx.s.stripe(fp)
	st.mu.Lock()
	defer st.mu.Unlock()

	sl, ok := st.data[fp]
	recorded := tx.recorded(fp)
	next, op := fn(sl.value, ok)

	switch op {
	case OpUpdate:
		inFlight := sl.inFlight
		// Mark this stream as infligh
		if !recorded || !ok {
			inFlight++
		}
		if !ok {
			tx.s.size.Add(1)
		}
		st.data[fp] = slot[V]{value: next, inFlight: inFlight}
	case OpDelete:
		if !ok {
			return
		}
		delete(st.data, fp)
		tx.s.size.Add(-1)
	default:
		return
	}

	if !recorded {
		tx.record(fp, undoSlot[V]{value: sl.value, existed: ok})
	}
}

// Commit keeps the changes and lets flushes take the Tx's streams again. It
// does nothing once the Tx has ended.
func (tx *Tx[V]) Commit() {
	if tx.hasFirst {
		tx.commit(tx.firstFP)
	}
	for fp := range tx.undo {
		tx.commit(fp)
	}
	tx.finish()
}

func (tx *Tx[V]) commit(fp model.Fingerprint) {
	st := tx.s.stripe(fp)
	st.mu.Lock()
	defer st.mu.Unlock()

	if sl, ok := st.data[fp]; ok {
		sl.inFlight--
		st.data[fp] = sl
	}
}

// Rollback puts every stream the Tx changed back to what it held before the Tx
// first changed it. It does nothing once the Tx has ended.
func (tx *Tx[V]) Rollback() {
	if tx.hasFirst {
		tx.rollback(tx.firstFP, tx.first)
	}
	for fp, e := range tx.undo {
		tx.rollback(fp, e)
	}
	tx.finish()
}

func (tx *Tx[V]) rollback(fp model.Fingerprint, e undoSlot[V]) {
	st := tx.s.stripe(fp)
	st.mu.Lock()
	defer st.mu.Unlock()

	sl, ok := st.data[fp]
	switch {
	case e.existed:
		var inFlight int32
		if ok {
			inFlight = sl.inFlight - 1
		} else {
			tx.s.size.Add(1)
		}
		st.data[fp] = slot[V]{value: e.value, inFlight: inFlight}
	case ok:
		delete(st.data, fp)
		tx.s.size.Add(-1)
	}
}

func (tx *Tx[V]) finish() {
	var zero undoSlot[V]
	tx.hasFirst = false
	tx.first = zero
	tx.undo = nil
}

func (tx *Tx[V]) recorded(fp model.Fingerprint) bool {
	if tx.hasFirst && tx.firstFP == fp {
		return true
	}
	_, ok := tx.undo[fp]
	return ok
}

func (tx *Tx[V]) record(fp model.Fingerprint, e undoSlot[V]) {
	if !tx.hasFirst {
		tx.hasFirst = true
		tx.firstFP = fp
		tx.first = e
		return
	}
	if tx.undo == nil {
		tx.undo = make(map[model.Fingerprint]undoSlot[V])
	}
	tx.undo[fp] = e
}
