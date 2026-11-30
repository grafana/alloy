package buffer

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/tsdb/encoding"

	"github.com/grafana/alloy/internal/component/common/loki"
)

// recordV1 is the only record version written so far.
//
// We don't reuse the loki.write WAL record format because it splits series
// and entries into two wlog records, which can land in different segments.
// Evicting whole segments would then leave entries without their labels.
// Every record here carries the labels of its streams.
//
// Layout:
//
//	byte    version
//	uvarint number of streams
//	per stream:
//	  uvarint number of labels, then (uvarint-prefixed name, value) pairs
//	  uvarint number of entries
//	  per entry:
//	    varint  timestamp in Unix nanoseconds
//	    uvarint-prefixed line
//	    uvarint number of structured metadata pairs, then (name, value) pairs
const recordV1 byte = 1

// stream is a group of entries that share a label set.
type stream struct {
	labels  model.LabelSet
	entries []push.Entry
}

// batch groups entries by label set while keeping per-stream order.
type batch struct {
	streams []stream
	index   map[model.Fingerprint]int
	bytes   int
}

func newBatch() *batch {
	return &batch{index: make(map[model.Fingerprint]int)}
}

func (b *batch) add(lbls model.LabelSet, e push.Entry) {
	fp := lbls.Fingerprint()
	i, ok := b.index[fp]
	if !ok {
		i = len(b.streams)
		b.index[fp] = i
		b.streams = append(b.streams, stream{labels: lbls})
	}
	b.streams[i].entries = append(b.streams[i].entries, e)
	b.bytes += entrySize(lbls, e)
}

func (b *batch) len() int {
	n := 0
	for _, s := range b.streams {
		n += len(s.entries)
	}
	return n
}

func (b *batch) reset() {
	b.streams = b.streams[:0]
	clear(b.index)
	b.bytes = 0
}

// entrySize estimates how many bytes an entry adds to a record.
func entrySize(lbls model.LabelSet, e push.Entry) int {
	le := loki.Entry{Labels: lbls, Entry: e}
	return le.Size()
}

func encodeRecord(b *batch, buf []byte) []byte {
	enc := encoding.Encbuf{B: buf[:0]}
	enc.PutByte(recordV1)
	enc.PutUvarint(len(b.streams))

	names := make([]string, 0, 16)
	for _, s := range b.streams {
		names = names[:0]
		for n := range s.labels {
			names = append(names, string(n))
		}
		slices.Sort(names)

		enc.PutUvarint(len(names))
		for _, n := range names {
			enc.PutUvarintStr(n)
			enc.PutUvarintStr(string(s.labels[model.LabelName(n)]))
		}

		enc.PutUvarint(len(s.entries))
		for _, e := range s.entries {
			enc.PutVarint64(e.Timestamp.UnixNano())
			enc.PutUvarintStr(e.Line)
			enc.PutUvarint(len(e.StructuredMetadata))
			for _, l := range e.StructuredMetadata {
				enc.PutUvarintStr(l.Name)
				enc.PutUvarintStr(l.Value)
			}
		}
	}
	return enc.Get()
}

var errUnknownRecord = errors.New("unknown record version")

func decodeRecord(rec []byte) ([]stream, error) {
	dec := encoding.Decbuf{B: rec}
	if v := dec.Byte(); dec.Err() == nil && v != recordV1 {
		return nil, fmt.Errorf("%w: %d", errUnknownRecord, v)
	}

	nStreams := dec.Uvarint()
	if dec.Err() != nil {
		return nil, dec.Err()
	}

	// Each stream needs at least two bytes, so a bigger count means the
	// record is corrupt. This also bounds the allocation below.
	if nStreams > len(dec.B) {
		return nil, fmt.Errorf("record claims %d streams in %d bytes", nStreams, len(dec.B))
	}

	streams := make([]stream, 0, nStreams)
	for range nStreams {
		nLabels := dec.Uvarint()
		lbls := make(model.LabelSet, min(nLabels, len(dec.B)))
		for i := 0; i < nLabels && dec.Err() == nil; i++ {
			name := dec.UvarintStr()
			value := dec.UvarintStr()
			lbls[model.LabelName(name)] = model.LabelValue(value)
		}

		nEntries := dec.Uvarint()
		entries := make([]push.Entry, 0, min(nEntries, len(dec.B)))
		for i := 0; i < nEntries && dec.Err() == nil; i++ {
			ts := dec.Varint64()
			line := dec.UvarintStr()
			nMeta := dec.Uvarint()
			var meta push.LabelsAdapter
			if nMeta > 0 {
				meta = make(push.LabelsAdapter, 0, min(nMeta, len(dec.B)))
				for j := 0; j < nMeta && dec.Err() == nil; j++ {
					meta = append(meta, push.LabelAdapter{Name: dec.UvarintStr(), Value: dec.UvarintStr()})
				}
			}
			entries = append(entries, push.Entry{
				Timestamp:          time.Unix(0, ts),
				Line:               line,
				StructuredMetadata: meta,
			})
		}

		if dec.Err() != nil {
			return nil, dec.Err()
		}
		streams = append(streams, stream{labels: lbls, entries: entries})
	}

	if dec.Err() != nil {
		return nil, dec.Err()
	}
	if len(dec.B) > 0 {
		return nil, fmt.Errorf("unexpected %d bytes left in record", len(dec.B))
	}
	return streams, nil
}

// withoutLabel returns a copy of lbls without name. The input is shared with
// other receivers of the same fanout, so it must not be modified.
func withoutLabel(lbls model.LabelSet, name model.LabelName) model.LabelSet {
	out := make(model.LabelSet, len(lbls))
	for k, v := range lbls {
		if k != name {
			out[k] = v
		}
	}
	return out
}
