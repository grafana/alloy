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
	data map[model.Fingerprint]V
}

// New returns a State with room for about expected streams. The hint is often
// user supplied, so what is pre-allocated is capped. The stripe maps grow on
// demand, so more streams still work, they just pay for the growth.
func New[V any](expected int) *State[V] {
	perStripe := min(expected/stripeCount+1, maxPreallocPerStripe)

	s := &State[V]{}
	for i := range s.stripes {
		s.stripes[i].data = make(map[model.Fingerprint]V, perStripe)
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

// Compute runs fn under the stream's lock. fn gets what the stream holds and
// whether it holds anything, and returns a value and what to do with it.
func (s *State[V]) Compute(fp model.Fingerprint, fn func(held V, ok bool) (V, ComputeOp)) {
	st := s.stripe(fp)
	st.mu.Lock()
	defer st.mu.Unlock()

	held, ok := st.data[fp]
	next, op := fn(held, ok)

	switch op {
	case OpUpdate:
		st.data[fp] = next
		if !ok {
			s.size.Add(1)
		}
	case OpDelete:
		if ok {
			delete(st.data, fp)
			s.size.Add(-1)
		}
	}
}

// FlushIf removes and returns every stream for which fn returns true. It locks
// one stripe at a time, so it does not see a consistent view of all streams.
func (s *State[V]) FlushIf(fn func(V) bool) []V {
	var out []V
	for i := range s.stripes {
		st := &s.stripes[i]
		st.mu.Lock()
		for fp, v := range st.data {
			if !fn(v) {
				continue
			}
			delete(st.data, fp)
			s.size.Add(-1)
			out = append(out, v)
		}
		st.mu.Unlock()
	}
	return out
}

// FlushIfAtLeast removes and returns every stream when at least n are held.
// Only one caller flushes at a time, others return nil instead of waiting for
// the stripe locks.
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
	return s.flushLocked()
}

// FlushAll removes and returns every stream.
func (s *State[V]) FlushAll() []V {
	s.lockAll()
	defer s.unlockAll()
	return s.flushLocked()
}

func (s *State[V]) flushLocked() []V {
	out := make([]V, 0, int(s.size.Load()))
	for i := range s.stripes {
		for _, v := range s.stripes[i].data {
			out = append(out, v)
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
