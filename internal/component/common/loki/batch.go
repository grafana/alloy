package loki

import (
	"slices"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
)

// Batch is a group of streams. Copies of a Batch share the same data, so a
// change made through one copy is seen by all of them. Use Clone for an
// independent copy.
type Batch struct {
	s *batchState
}

// NewBatch creates an empty Batch.
func NewBatch() Batch {
	return Batch{s: &batchState{}}
}

// Add adds a stream to the batch.
// Ownership of the stream data is transferred to the batch and it must not be
// mutated or retained after calling Add.
func (b *Batch) Add(stream Stream) {
	b.state().add(stream)
	b.s.entryLen += len(stream.Entries)
}

// AddEntry adds a single entry to the stream matching labels, creating it if it
// does not exist yet. created is used to update the stream's oldest created
// timestamp.
func (b *Batch) AddEntry(labels model.LabelSet, created int64, entry push.Entry) {
	b.state().addEntry(labels, created, entry)
	b.s.entryLen += 1
}

// FilterMap calls fn for each entry in the batch. fn returns the entry to keep
// and whether to keep it. If keep is false the entry is dropped. Kept entries
// are written back, and entries whose labels change are moved to a different stream.
func (b *Batch) FilterMap(fn func(entry Entry) (Entry, bool)) {
	b.state().filterMap(fn)
}

// FilterMapStreams calls fn once for each stream in the batch. fn returns the
// stream to keep and whether to keep it. If keep is false the stream and all of
// its entries are dropped.
func (b *Batch) FilterMapStreams(fn func(stream Stream) (Stream, bool)) {
	b.state().filterMapStreams(fn)
}

// StreamLen returns the number of streams in the batch.
func (b *Batch) StreamLen() int {
	return len(b.state().streams)
}

// EntryLen returns the number of entries in the batch.
func (b *Batch) EntryLen() int {
	return b.state().entryLen
}

// Clone returns a clone of the batch.
func (b *Batch) Clone() Batch {
	s := b.state()
	clone := &batchState{
		streams:  make([]Stream, 0, len(s.streams)),
		entryLen: s.entryLen,
	}

	for _, stream := range s.streams {
		clone.streams = append(clone.streams, stream.clone())
	}

	return Batch{s: clone}
}

// CloneInto replaces the content of dst with a clone of b.
func (b *Batch) CloneInto(dst *Batch) {
	dst.Reset()
	src, ds := b.state(), dst.s
	for _, stream := range src.streams {
		entries := ds.takeSpare()
		for _, entry := range stream.Entries {
			// Components can modify the structured metadata in place, so the clone needs its own copy.
			entry.StructuredMetadata = slices.Clone(entry.StructuredMetadata)
			entries = append(entries, entry)
		}
		stream.Entries = entries
		ds.streams = append(ds.streams, stream)
	}
	ds.entryLen = src.entryLen
}

// Streams returns all streams in the batch.
// The streams are still owned by the batch and must not be mutated.
func (b *Batch) Streams() []Stream {
	return b.state().streams
}

// Reset clears the batch so it can be reused.
func (b *Batch) Reset() {
	s := b.state()
	for _, stream := range s.streams {
		// Clear up to cap so entries cut by FilterMap do not keep their lines alive.
		s.spare = append(s.spare, clearSlice(stream.Entries[:cap(stream.Entries)]))
	}

	s.entryLen = 0
	// Clear up to cap so streams cut by FilterMap and FilterMapStreams do not keep their data alive.
	s.streams = clearSlice(s.streams[:cap(s.streams)])
}

// state returns the shared state, creating it for a zero Batch.
func (b *Batch) state() *batchState {
	if b.s == nil {
		b.s = &batchState{}
	}
	return b.s
}

type batchState struct {
	entryLen int
	streams  []Stream

	// spare holds entry buffers kept by Reset for addEntry to reuse.
	spare [][]push.Entry
}

func (b *batchState) add(stream Stream) {
	i, fp := b.streamIndex(stream.Labels)
	if i >= 0 {
		s := &b.streams[i]
		s.Entries = append(s.Entries, stream.Entries...)
		s.updateCreated(stream.created)
		return
	}
	stream.fp = fp
	b.streams = append(b.streams, stream)
}

func (b *batchState) addEntry(labels model.LabelSet, created int64, entry push.Entry) {
	i, fp := b.streamIndex(labels)
	if i >= 0 {
		s := &b.streams[i]
		s.Entries = append(s.Entries, entry)
		s.updateCreated(created)
		return
	}

	stream := NewStreamWithCreatedUnixMicro(labels, created, append(b.takeSpare(), entry)...)
	stream.fp = fp
	b.streams = append(b.streams, stream)
}

// streamIndex returns the index of the stream matching labels, or -1 together
// with the fingerprint of labels for the new stream.
func (b *batchState) streamIndex(labels model.LabelSet) (int, model.Fingerprint) {
	// With a single stream a direct comparison is cheaper than hashing.
	if len(b.streams) == 1 && b.streams[0].Labels.Equal(labels) {
		return 0, b.streams[0].fp
	}

	fp := labels.FastFingerprint()
	i := slices.IndexFunc(b.streams, func(s Stream) bool {
		return s.fp == fp && s.Labels.Equal(labels)
	})
	return i, fp
}

func (b *batchState) filterMap(fn func(entry Entry) (Entry, bool)) {
	var (
		newLen int
		moves  []Entry
	)

	// Process each entry and compact each stream in place.
	// Kept entries are written back, dropped entries are skipped, and moved
	// entries are deferred so we do not mutate the stream set while iterating it.
	for i := range b.streams {
		var (
			// dst is where the next kept entry is written. It only moves forward
			// when an entry is kept, so it never gets ahead of the entry being read
			// and we only write to slots the loop has already read.
			dst    = 0
			stream = &b.streams[i]
		)

		for _, e := range stream.Entries {
			// FIXME(kalleep): When we implement https://github.com/grafana/alloy/issues/6835
			// we no longer need to clone stream labels here.
			entry, keep := fn(NewEntryWithCreatedUnixMicro(stream.Labels.Clone(), stream.created, e))
			if !keep {
				continue
			}

			if !stream.Labels.Equal(entry.Labels) {
				moves = append(moves, entry)
				newLen++

				continue
			}

			stream.Entries[dst] = entry.Entry
			dst++
			newLen++
		}

		// Entries from dst onwards were either dropped or saved in moves, so it is
		// safe to cut them here and let add reuse that spare capacity.
		stream.Entries = stream.Entries[:dst]
	}

	// Reinsert entries whose labels changed into their destination streams.
	for _, moved := range moves {
		b.addEntry(moved.Labels, moved.Created(), moved.Entry)
	}
	b.entryLen = newLen

	// Remove any empty streams.
	streamDst := 0
	for i := range b.streams {
		if len(b.streams[i].Entries) == 0 {
			continue
		}
		b.streams[streamDst] = b.streams[i]
		streamDst++
	}
	b.streams = b.streams[:streamDst]
}

func (b *batchState) filterMapStreams(fn func(stream Stream) (Stream, bool)) {
	var (
		newLen int
		// dst is where the next kept stream is written. It only moves forward when
		// a stream is kept, so it never gets ahead of i and we only write to slots
		// the loop has already read.
		dst   int
		moves []Stream
	)

	// Process each stream and compact the stream slice in place. Dropped streams
	// are skipped, and streams whose labels changed are deferred into moves so we
	// do not mutate the stream set while iterating it. They are reinserted below
	// and may merge into an existing stream.
	for i := range b.streams {
		stream, keep := fn(Stream{
			// FIXME(kalleep): When we implement https://github.com/grafana/alloy/issues/6835
			// we no longer need to clone stream labels here.
			Labels:  b.streams[i].Labels.Clone(),
			Entries: b.streams[i].Entries,
			created: b.streams[i].created,
		})
		if !keep {
			continue
		}

		newLen += len(stream.Entries)

		if !b.streams[i].Labels.Equal(stream.Labels) {
			moves = append(moves, stream)
			continue
		}

		// fp is not passed to fn, labels are unchanged so the stored fp is still valid.
		stream.fp = b.streams[i].fp
		b.streams[dst] = stream
		dst++
	}

	// Streams from dst onwards were either dropped or saved in moves, so it is
	// safe to cut them here and let add reuse those slots.
	b.streams = b.streams[:dst]

	// Reinsert streams whose labels changed into their destination streams.
	for _, moved := range moves {
		b.add(moved)
	}

	b.entryLen = newLen
}

// takeSpare returns an empty entry buffer kept by Reset, or nil if there is none.
func (b *batchState) takeSpare() []push.Entry {
	n := len(b.spare)
	if n == 0 {
		return nil
	}
	entries := b.spare[n-1]
	b.spare[n-1] = nil
	b.spare = b.spare[:n-1]
	return entries
}

// NewStream creates a Stream that owns the provided labels and entries.
func NewStream(labels model.LabelSet, entries ...push.Entry) Stream {
	return NewStreamWithCreatedUnixMicro(labels, time.Now().UnixMicro(), entries...)
}

func NewStreamWithCreatedUnixMicro(labels model.LabelSet, created int64, entries ...push.Entry) Stream {
	return Stream{
		Labels:  labels,
		Entries: entries,
		created: created,
	}
}

// Stream is a group of entries sharing the same labels.
type Stream struct {
	Labels  model.LabelSet
	Entries []push.Entry

	// created is a unix timestamp in micro seconds.
	// This is used to track how long it takes for a stream
	// from it's source to being sent over the wire.
	created int64
	// fp is only valid for streams stored in a Batch.
	fp model.Fingerprint
}

func (s Stream) Created() int64 {
	return s.created
}

// updateCreated keeps the oldest non-zero created timestamp.
func (s *Stream) updateCreated(created int64) {
	if created != 0 && (s.created == 0 || created < s.created) {
		s.created = created
	}
}

// clone returns a clone of the stream that shares its labels. This is safe
// because a Batch only changes labels by replacing them.
func (s Stream) clone() Stream {
	cloned := Stream{
		Labels:  s.Labels,
		created: s.created,
		Entries: make([]push.Entry, 0, len(s.Entries)),
		fp:      s.fp,
	}
	for _, entry := range s.Entries {
		e := push.Entry{
			Timestamp:          entry.Timestamp,
			Line:               entry.Line,
			StructuredMetadata: slices.Clone(entry.StructuredMetadata),
		}

		cloned.Entries = append(cloned.Entries, e)
	}
	return cloned
}

// clearSlice zeroes s and returns it truncated.
func clearSlice[T any](s []T) []T {
	clear(s)
	return s[:0]
}
