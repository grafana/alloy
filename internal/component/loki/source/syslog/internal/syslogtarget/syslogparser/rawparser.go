package syslogparser

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"iter"
	"strconv"
	"unicode"

	"github.com/leodido/go-syslog/v4"
)

// IterStreamRaw returns an iterator to read syslog lines from a stream without contents parsing.
//
// Delimiter argument is used to determine line end for non-transparent framing.
// Octet counted frames longer than maxMessageLength are rejected with an error.
func IterStreamRaw(r io.Reader, delimiter byte, maxMessageLength int) iter.Seq2[*syslog.Base, error] {
	return iterRaw(r, func(src *bufio.Reader) (*syslog.Base, error) {
		return parseLineRaw(src, delimiter, maxMessageLength)
	})
}

// IterDatagramRaw returns an iterator to read syslog lines from a single datagram without contents parsing.
//
// Unlike [IterStreamRaw], it doesn't detect octet counting. That framing only applies to stream transports,
// so leading digits in a datagram are part of the message.
// See https://datatracker.ietf.org/doc/html/rfc5426#section-3.1 for details.
func IterDatagramRaw(r io.Reader, delimiter byte) iter.Seq2[*syslog.Base, error] {
	return iterRaw(r, func(src *bufio.Reader) (*syslog.Base, error) {
		return parseDelimitedLineRaw(src, delimiter)
	})
}

func iterRaw(r io.Reader, parseLine func(*bufio.Reader) (*syslog.Base, error)) iter.Seq2[*syslog.Base, error] {
	return func(yield func(*syslog.Base, error) bool) {
		buf := bufio.NewReaderSize(r, 1<<10)
		for {
			r, err := parseLine(buf)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					yield(nil, err)
				}

				return
			}

			// skip empty lines
			if r == nil {
				continue
			}

			if !yield(r, nil) {
				return
			}
		}
	}
}

func parseLineRaw(src *bufio.Reader, delimiter byte, maxMessageLength int) (*syslog.Base, error) {
	b, err := src.ReadByte()
	if err != nil {
		return nil, err
	}

	// TODO: use bytebufferpool?
	_ = src.UnreadByte()
	ftype := framingTypeFromFirstByte(b)
	if ftype == framingTypeOctetCounting {
		contentLength, err := readFrameLength(src)
		if err != nil {
			return nil, fmt.Errorf("failed to read octet length header: %w", err)
		}

		// The length comes from the sender, check it before allocating a buffer for it.
		if contentLength > maxMessageLength {
			return nil, fmt.Errorf("message length (%d) exceeds maximum length (%d)", contentLength, maxMessageLength)
		}

		// The .Read() method in bufio.Reader will return only buffered data.
		// io.ReadFull will saturate a whole buffer with desired content length.
		// Also, it will return an error if bytes read are less than contentLength.
		buff := make([]byte, contentLength)
		n, err := io.ReadFull(src, buff)
		if err != nil {
			return nil, fmt.Errorf("cannot read message: %w (length: %d)", err, contentLength)
		}

		if n == 0 {
			return nil, fmt.Errorf("empty buffer returned (expected: %d)", contentLength)
		}

		buff = buff[:n]
		return readLogLine(buff), nil
	}

	// NOTE: CEF logs don't have log priority prefix and will be detected as [framingTypeUnknown], but logic still the same.
	return parseDelimitedLineRaw(src, delimiter)
}

func parseDelimitedLineRaw(src *bufio.Reader, delimiter byte) (*syslog.Base, error) {
	buff, err := src.ReadBytes(delimiter)
	if err != nil {
		// Ignore io.EOF if some data was returned
		if !errors.Is(err, io.EOF) || len(buff) == 0 {
			return nil, err
		}
	}

	if len(buff) == 0 {
		return nil, nil
	}

	// trim potential newline leftovers if called sequentially inside TCP conn.
	buff = bytes.TrimFunc(buff, unicode.IsSpace)
	if len(buff) == 0 {
		return nil, nil
	}

	return readLogLine(buff), nil
}

func readLogLine(line []byte) *syslog.Base {
	out := &syslog.Base{}
	line = readSeverity(line, out)

	msg := string(bytes.TrimSpace(line))
	out.Message = &msg
	return out
}

func readSeverity(line []byte, dst *syslog.Base) (next []byte) {
	// priority has to be in format '<0-9+>'
	if len(line) < 3 || line[0] != '<' {
		return line
	}

	buff := line[1:]
	priority := uint(0)
	for i, v := range buff {
		if v == '>' {
			if i == 0 || priority > 255 {
				return line
			}

			dst.ComputeFromPriority(uint8(priority))
			buff = buff[i+1:]
			return buff
		}

		if !isDigit(v) {
			return line
		}

		priority *= 10
		priority += uint(v - '0')
	}

	return line
}

func readFrameLength(r *bufio.Reader) (flen int, err error) {
	// log lines with octet counted framing start with length.
	// Example: `114 <34>1 2025-01-03T14:07:15.003Z message...`
	part, err := r.ReadString(' ')
	if err != nil {
		return 0, fmt.Errorf("%w (read: %q)", err, part)
	}

	if len(part) == 0 {
		return 0, errors.New("missing octet length")
	}

	// ReadString returns value with its delimiter
	part = part[:len(part)-1]
	c, err := strconv.Atoi(part)
	if err != nil {
		return 0, fmt.Errorf("failed to parse octet length from %q: %w", part, err)
	}

	return c, nil
}
