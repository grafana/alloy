package tail

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"log/slog"
	"unsafe"

	"golang.org/x/text/encoding"
)

const (
	defaultBufSize = 4096

	// maxRetainedBufSize caps the pending buffer capacity kept between lines, so
	// one very long line doesn't pin its allocation for the tailer's lifetime.
	maxRetainedBufSize = 1 << 20 // 1MiB
)

// newReader creates a new reader that is used to read from file.
func newReader(logger *slog.Logger, f io.ReadSeeker, offset int64, maxLineSize int, enc encoding.Encoding, compression string, startFromEnd bool) (*reader, error) {
	rr, err := newReaderAt(f, compression, 0)
	if err != nil {
		return nil, err
	}

	offsetAfterBOM, bom := detectBOM(rr, offset)
	enc = resolveEncodingFromBOM(bom, enc)

	var (
		decoder = enc.NewDecoder()
		encoder = enc.NewEncoder()
	)

	nl, err := encodedNewline(encoder)
	if err != nil {
		return nil, err
	}

	cr, err := encodedCarriageReturn(encoder)
	if err != nil {
		return nil, err
	}

	if offset == 0 && startFromEnd {
		offset, err = lastNewline(f, nl)
		if err != nil {
			logger.Error("failed to get a position from the end of the file, default to start of file", "error", err)
		}
	}

	if offsetAfterBOM > offset {
		offset = offsetAfterBOM
	}

	rr, err = newReaderAt(f, compression, offset)
	if err != nil {
		return nil, err
	}

	// Long lines are split every maxLineSize bytes. If that is not a multiple
	// of the encoding's code unit size, a cut lands inside a code unit and
	// shifts the remaining bytes. The newline width equals the code unit size,
	// so rounding down to a multiple of it keeps cuts aligned.
	if maxLineSize > 0 {
		maxLineSize = max(len(nl), maxLineSize-maxLineSize%len(nl))
	}

	return &reader{
		seeker:      f,
		pos:         offset,
		br:          bufio.NewReader(rr),
		maxLineSize: maxLineSize,
		decoder:     decoder,
		nl:          nl,
		lastNl:      nl[len(nl)-1],
		cr:          cr,
		compression: compression,
		pending:     make([]byte, 0, defaultBufSize),
	}, nil
}

type reader struct {
	seeker       io.ReadSeeker
	br           *bufio.Reader
	pos          int64
	pending      []byte
	trailingNuls int64
	nulEOF       int64
	maxLineSize  int

	compression string
	decoder     *encoding.Decoder

	nl     []byte
	lastNl byte
	cr     []byte
}

// next reads and returns the next complete line from the file.
// It will return EOF if there is no more data to read.
func (r *reader) next() (string, error) {
	if line, ok := r.consumeLine(); ok {
		r.nulEOF = 0
		return r.decode(line)
	}

	for {
		// Read more data up until the last byte of nl.
		chunk, err := r.br.ReadSlice(r.lastNl)
		if len(chunk) > 0 {
			r.appendChunk(chunk)

			if line, ok := r.consumeLine(); ok {
				r.nulEOF = 0
				return r.decode(line)
			}
		}

		// ReadSlice does not allocate; it returns a slice into bufio's buffer and advances
		// the read position. If we did not find a full line or got ErrBufferFull, loop and call again.
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) {
				if seekErr := r.rewindTrailingNuls(); seekErr != nil {
					return "", seekErr
				}
			}
			return "", err
		}
	}
}

// appendChunk appends chunk to pending while deferring trailing NUL code units
// on uncompressed files so pre-allocated zero-filled tails at EOF are not
// buffered or split by maxLineSize.
func (r *reader) appendChunk(chunk []byte) {
	if r.compression != "" {
		r.pending = append(r.pending, chunk...)
		return
	}

	unitSize := len(r.nl)

	// Fast path: no deferred NULs and chunk ends with a non-zero byte.
	if r.trailingNuls == 0 && len(chunk) >= unitSize && chunk[len(chunk)-1] != 0 {
		r.pending = append(r.pending, chunk...)
		return
	}

	if r.trailingNuls > 0 {
		if isAllZero(chunk) {
			r.trailingNuls += int64(len(chunk))
			return
		}
		r.materializeNuls()
	}

	r.pending = append(r.pending, chunk...)

	// Only peel off complete code units when pending is aligned to unitSize.
	if len(r.pending)%unitSize == 0 {
		i := len(r.pending)
		for i >= unitSize && isAllZero(r.pending[i-unitSize:i]) {
			i -= unitSize
		}
		if i < len(r.pending) {
			r.trailingNuls += int64(len(r.pending) - i)
			r.pending = r.pending[:i]
		}
	}
}

func (r *reader) materializeNuls() {
	if r.trailingNuls == 0 {
		return
	}
	n := int(r.trailingNuls)
	oldLen := len(r.pending)
	if cap(r.pending) >= oldLen+n {
		r.pending = r.pending[:oldLen+n]
		clear(r.pending[oldLen:])
	} else {
		grown := make([]byte, oldLen+n)
		copy(grown, r.pending)
		r.pending = grown
	}
	r.trailingNuls = 0
}

// rewindTrailingNuls seeks the underlying file back to the start of any trailing
// NUL region at EOF and records the observed EOF offset in nulEOF.
func (r *reader) rewindTrailingNuls() error {
	if r.compression != "" {
		return nil
	}

	// If pending itself is all zeros (for example an incomplete multi-byte NUL
	// unit at EOF), treat it as trailing NULs as well.
	if len(r.pending) > 0 && isAllZero(r.pending) {
		r.trailingNuls += int64(len(r.pending))
		r.pending = r.pending[:0]
	}

	if r.trailingNuls == 0 {
		return nil
	}

	target := r.consumed()
	r.nulEOF = target + r.trailingNuls
	r.trailingNuls = 0

	if _, err := r.seeker.Seek(target, io.SeekStart); err != nil {
		return err
	}
	r.br.Reset(r.seeker)
	return nil
}

func isAllZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// flush returns any remaining buffered data as a line, even if it doesn't end with a newline.
// This should be used when reaching EOF to handle the final partial line in the file.
// Returns io.EOF if there is no pending data.
func (r *reader) flush() (string, error) {
	r.trailingNuls = 0
	r.nulEOF = 0
	if len(r.pending) == 0 {
		return "", io.EOF
	}

	line := r.pending[:]
	r.pos += int64(len(line))
	r.pending = r.pending[:0]
	r.trimPending()
	return r.decode(bytes.TrimSuffix(bytes.TrimSuffix(line, r.nl), r.cr))
}

func (r *reader) decode(line []byte) (string, error) {
	// Decode the line we have consumed.
	converted, err := r.decoder.Bytes(line)
	if err != nil {
		return "", err
	}

	// It is safe to convert this into a string here because converter will always copy
	// the bytes given to it, even Nop decoder will do that.
	return unsafe.String(unsafe.SliceData(converted), len(converted)), nil
}

// consumeLine returns the next line from pending, without the delimiter. If
// pending holds more than maxLineSize bytes, it returns the first maxLineSize
// bytes instead and keeps the rest. It returns false when neither applies.
func (r *reader) consumeLine() ([]byte, bool) {
	// We never buffer beyond a newline, so if pending ends with one it holds
	// exactly one line.
	if bytes.HasSuffix(r.pending, r.nl) {
		line := r.pending[:len(r.pending)-len(r.nl)]

		// If the line fits within maxLineSize, emit it whole instead of splitting it into a boundary chunk.
		if r.fitsMaxLineSize(line) {
			r.pending = r.pending[:0]
			r.trimPending()

			// Advance the position on bytes we have consumed.
			r.pos += int64(len(line) + len(r.nl))
			return bytes.TrimSuffix(line, r.cr), true
		}
	}

	// If we have buffered over maxLineSize we emit it as a line and advance position.
	if !r.fitsMaxLineSize(r.pending) {
		// Here we need to copy the bytes because we reuse pending between calls.
		partial := make([]byte, r.maxLineSize)
		copy(partial, r.pending[:r.maxLineSize])

		// Copy remaining bytes to the beginning of the buffer.
		n := copy(r.pending, r.pending[r.maxLineSize:])
		r.pending = r.pending[:n]

		// Advance the position on the partial line we have consumed.
		r.pos += int64(len(partial))
		return partial, true
	}

	return nil, false
}

// fitsMaxLineSize reports whether line is within maxLineSize. A trailing CR is
// not counted, so a CRLF is never split between two lines.
func (r *reader) fitsMaxLineSize(line []byte) bool {
	if r.maxLineSize <= 0 {
		return true
	}

	maxLineSize := r.maxLineSize
	if bytes.HasSuffix(line, r.cr) {
		maxLineSize += len(r.cr)
	}

	return len(line) <= maxLineSize
}

// trimPending releases the pending buffer when its capacity exceeds
// maxRetainedBufSize. This prevents a single long line from keeping a large
// buffer alive for the lifetime of the tailer.
func (r *reader) trimPending() {
	if cap(r.pending) > maxRetainedBufSize {
		r.pending = make([]byte, 0, defaultBufSize)
	}
}

// position returns the byte offset for completed lines,
// not necessarily all bytes consumed from the file.
func (r *reader) position() int64 {
	return r.pos
}

// consumed returns the number of bytes read from the file, including a pending
// partial line. It matches the file offset once next has returned io.EOF.
func (r *reader) consumed() int64 {
	return r.pos + int64(len(r.pending))
}

// reset prepares the reader for a new file handle, assuming the same encoding.
func (r *reader) reset(f io.ReadSeeker, offset int64) error {
	rr, err := newReaderAt(f, r.compression, 0)
	if err != nil {
		return err
	}

	offset, _ = detectBOM(rr, offset)
	rr, err = newReaderAt(f, r.compression, offset)
	if err != nil {
		return err
	}

	r.seeker = f
	r.br.Reset(rr)
	r.pos = offset
	r.pending = make([]byte, 0, defaultBufSize)
	r.trailingNuls = 0
	r.nulEOF = 0
	return nil
}

func newReaderAt(f io.ReadSeeker, compression string, offset int64) (io.Reader, error) {
	// NOTE: If compression is used we always need to read from the beginning.
	if compression != "" {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
	}

	var (
		reader io.Reader
		err    error
	)

	switch compression {
	case "gz":
		reader, err = gzip.NewReader(f)
	case "z":
		reader, err = zlib.NewReader(f)
	case "bz2":
		reader = bzip2.NewReader(f)
	default:
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}

		reader = f
	}

	if err != nil {
		return nil, err
	}

	// NOTE: If compression is used there is no easy way to seek to correct offset in the file
	// because the offset we store is for uncompressed data. Instead we can discard until the correct
	// offset.
	if compression != "" && offset != 0 {
		// An offset at or past the end of the decompressed data means the file was already read,
		// so there is nothing left to read.
		if _, err := io.CopyN(io.Discard, reader, offset); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
	}

	return reader, nil
}
