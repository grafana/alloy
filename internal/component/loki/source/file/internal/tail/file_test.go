package tail

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/unicode"
)

func TestFile(t *testing.T) {
	t.Run("file must exist", func(t *testing.T) {
		_, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: "/no/such/file",
		})
		require.ErrorIs(t, err, os.ErrNotExist)

		name := createFile(t, "exists", "")
		defer removeFile(t, name)

		_, err = NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
		})
		require.NoError(t, err)
	})

	t.Run("over 4096 byte line", func(t *testing.T) {
		testString := strings.Repeat("a", 4098)

		name := createFile(t, "over4096", "test\n"+testString+"\nhello\nworld\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "test"}, 5, nil)
		verifyResult(t, file, &Line{Text: testString}, 4104, nil)
		verifyResult(t, file, &Line{Text: "hello"}, 4110, nil)
		verifyResult(t, file, &Line{Text: "world"}, 4116, nil)
		verifyResult(t, file, nil, 4116, io.EOF)
	})

	t.Run("splits oversized line", func(t *testing.T) {
		name := createFile(t, "split-max-line-size", "abcdefghij\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename:    name,
			MaxLineSize: 4,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "abcd"}, 4, nil)
		verifyResult(t, file, &Line{Text: "efgh"}, 8, nil)
		verifyResult(t, file, &Line{Text: "ij"}, 11, nil)
	})

	t.Run("does not emit empty line when newline lands on split boundary", func(t *testing.T) {
		name := createFile(t, "split-max-line-size-boundary", "abcdefgh\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename:    name,
			MaxLineSize: 4,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "abcd"}, 4, nil)
		verifyResult(t, file, &Line{Text: "efgh"}, 9, nil)
	})

	t.Run("does not emit empty line when newline lands on split boundary with cr", func(t *testing.T) {
		name := createFile(t, "split-max-line-size-boundary", "abcdefgh\r\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename:    name,
			MaxLineSize: 4,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "abcd"}, 4, nil)
		verifyResult(t, file, &Line{Text: "efgh"}, 10, nil)
	})

	t.Run("splits oversized compressed final line", func(t *testing.T) {
		fileName := createCompressedFile(t, "split-max-line-size.gz", "gz", strings.NewReader("abcdefghij"))
		defer removeFile(t, fileName)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename:    fileName,
			Compression: "gz",
			MaxLineSize: 4,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "abcd"}, 4, nil)
		verifyResult(t, file, &Line{Text: "efgh"}, 8, nil)
		verifyResult(t, file, nil, 8, io.EOF)
		line, err := file.Flush()
		require.NoError(t, err)
		require.Equal(t, "ij", line.Text)
		require.Equal(t, int64(10), file.Offset())
	})

	t.Run("read", func(t *testing.T) {
		name := createFile(t, "read", "hello\nworld\ntest\n")
		defer removeFile(t, name)

		const (
			first  = 6
			middle = 12
			end    = 17
		)

		t.Run("start", func(t *testing.T) {
			file, err := NewFile(logging.NewSlogNop(), &Config{
				Filename: name,
				Offset:   0,
			})
			require.NoError(t, err)
			defer file.Close()

			verifyResult(t, file, &Line{Text: "hello"}, first, nil)
			verifyResult(t, file, &Line{Text: "world"}, middle, nil)
			verifyResult(t, file, &Line{Text: "test"}, end, nil)
			verifyResult(t, file, nil, end, io.EOF)
		})

		t.Run("skip first", func(t *testing.T) {
			file, err := NewFile(logging.NewSlogNop(), &Config{
				Filename: name,
				Offset:   first,
			})
			require.NoError(t, err)
			defer file.Close()

			verifyResult(t, file, &Line{Text: "world"}, middle, nil)
			verifyResult(t, file, &Line{Text: "test"}, end, nil)
			verifyResult(t, file, nil, end, io.EOF)
		})

		t.Run("last", func(t *testing.T) {
			file, err := NewFile(logging.NewSlogNop(), &Config{
				Filename: name,
				Offset:   middle,
			})
			require.NoError(t, err)
			defer file.Close()

			verifyResult(t, file, &Line{Text: "test"}, end, nil)
			verifyResult(t, file, nil, end, io.EOF)
		})
	})

	t.Run("offset past end of file starts at the beginning", func(t *testing.T) {
		name := createFile(t, "shrunk", "hello\nworld\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Offset:   100,
			Filename: name,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "hello"}, 6, nil)
		verifyResult(t, file, &Line{Text: "world"}, 12, nil)
		verifyResult(t, file, nil, 12, io.EOF)
	})

	t.Run("offset past end of file starts at the beginning with start from end", func(t *testing.T) {
		name := createFile(t, "shrunk", "hello\nworld\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Offset:       100,
			StartFromEnd: true,
			Filename:     name,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "hello"}, 6, nil)
		verifyResult(t, file, &Line{Text: "world"}, 12, nil)
		verifyResult(t, file, nil, 12, io.EOF)
	})

	t.Run("partial line", func(t *testing.T) {
		name := createFile(t, "partial", "hello\nwo")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Offset:   0,
			Filename: name,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "hello"}, 6, nil)
		verifyResult(t, file, nil, 6, io.EOF)
		appendToFile(t, name, "rld\n")
		require.NoError(t, file.Wait(t.Context()))
		verifyResult(t, file, &Line{Text: "world"}, 12, nil)
		verifyResult(t, file, nil, 12, io.EOF)
	})

	t.Run("truncate in place keeps file handle", func(t *testing.T) {
		name := createFile(t, "truncate-in-place", "before-truncate\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "before-truncate"}, 16, nil)
		verifyResult(t, file, nil, 16, io.EOF)

		original := file.file
		truncateFile(t, name, "after-truncate\n")
		require.NoError(t, file.Wait(t.Context()))
		require.Same(t, original, file.file, "truncation should not close and reopen the file")
		verifyResult(t, file, &Line{Text: "after-truncate"}, 15, nil)
	})

	t.Run("truncate", func(t *testing.T) {
		name := createFile(t, "truncate", "a really long string goes here\nhello\nworld\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "a really long string goes here"}, 31, nil)
		verifyResult(t, file, &Line{Text: "hello"}, 37, nil)
		verifyResult(t, file, &Line{Text: "world"}, 43, nil)
		verifyResult(t, file, nil, 43, io.EOF)

		truncateFile(t, name, "h311o\nw0r1d\nendofworld\n")
		require.NoError(t, file.Wait(t.Context()))

		verifyResult(t, file, &Line{Text: "h311o"}, 6, nil)
		verifyResult(t, file, &Line{Text: "w0r1d"}, 12, nil)
		verifyResult(t, file, &Line{Text: "endofworld"}, 23, nil)
	})

	t.Run("stopped during wait", func(t *testing.T) {
		name := createFile(t, "stopped", "hello\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Offset:   0,
			Filename: name,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "hello"}, 6, nil)
		ctx, cancel := context.WithCancel(t.Context())

		go func() {
			time.Sleep(100 * time.Millisecond)
			cancel()
		}()

		require.ErrorIs(t, file.Wait(ctx), context.Canceled)
	})

	t.Run("stopped while waiting for file to be created", func(t *testing.T) {
		name := createFile(t, "removed", "hello\n")

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Offset:   0,
			Filename: name,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "hello"}, 6, nil)
		removeFile(t, name)
		verifyResult(t, file, nil, 6, io.EOF)
		ctx, cancel := context.WithCancel(t.Context())

		go func() {
			time.Sleep(100 * time.Millisecond)
			cancel()
		}()
		require.ErrorIs(t, file.Wait(ctx), context.Canceled)
	})

	t.Run("calls to next after stop", func(t *testing.T) {
		name := createFile(t, "stopped", "hello\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Offset:   0,
			Filename: name,
		})
		require.NoError(t, err)
		file.Close()

		verifyResult(t, file, nil, 0, fs.ErrClosed)
	})

	t.Run("file rotation drains remaining lines from old file", func(t *testing.T) {
		name := createFile(t, "rotation", "line1\nline2\nline3\nline4\npartial")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
		})
		require.NoError(t, err)
		defer file.Close()

		// Read first two lines
		verifyResult(t, file, &Line{Text: "line1"}, 6, nil)
		verifyResult(t, file, &Line{Text: "line2"}, 12, nil)

		// Rotate the file
		rotateFile(t, name, "newline1\nnewline2\n")

		// After rotation is detected, drain() should read all remaining
		// lines from the old file (line3, line4, partial) before reading from the new file.
		// Verify we get the remaining old lines first, then new lines
		verifyResult(t, file, &Line{Text: "line3"}, 18, nil)
		verifyResult(t, file, &Line{Text: "line4"}, 24, nil)
		verifyResult(t, file, nil, 24, io.EOF)
		require.NoError(t, file.Wait(t.Context()))
		verifyResult(t, file, &Line{Text: "partial"}, 31, nil)

		verifyResult(t, file, nil, 31, io.EOF)
		require.NoError(t, file.Wait(t.Context()))
		verifyResult(t, file, &Line{Text: "newline1"}, 9, nil)
		verifyResult(t, file, &Line{Text: "newline2"}, 18, nil)
	})

	t.Run("deleted while reading", func(t *testing.T) {
		name := createFile(t, "removed", "1\n2\n")
		file, err := NewFile(logging.NewSlogNop(), &Config{
			Offset:   0,
			Filename: name,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
		})
		require.NoError(t, err)
		defer file.Close()

		appended := make(chan struct{})
		deleteNow := make(chan struct{})
		go func() {
			appendToFile(t, name, "3\n4\n")
			close(appended)
			<-deleteNow
			_ = os.Remove(name)
		}()

		verifyResult(t, file, &Line{Text: "1"}, 2, nil)
		verifyResult(t, file, &Line{Text: "2"}, 4, nil)
		<-appended
		verifyResult(t, file, &Line{Text: "3"}, 6, nil)
		close(deleteNow)
		verifyResult(t, file, &Line{Text: "4"}, 8, nil)
	})

	t.Run("should handle atomic writes", func(t *testing.T) {
		name := createFile(t, "atomicwrite", "line1\nline2\nline3\nline4\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
		})
		require.NoError(t, err)
		defer file.Close()

		// Read first two lines
		verifyResult(t, file, &Line{Text: "line1"}, 6, nil)
		verifyResult(t, file, &Line{Text: "line2"}, 12, nil)
		atomicWrite(t, name, "line1\nline2\nline3\nline4\nnewline1\n")
		verifyResult(t, file, &Line{Text: "line3"}, 18, nil)
		verifyResult(t, file, &Line{Text: "line4"}, 24, nil)
		verifyResult(t, file, nil, 24, io.EOF)
		require.NoError(t, file.Wait(t.Context()))
		verifyResult(t, file, &Line{Text: "newline1"}, 33, nil)
	})

	t.Run("should handle atomic writes with new content", func(t *testing.T) {
		name := createFile(t, "atomicwrite", "line1\nline2\nline3\nline4\n")
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
		})
		require.NoError(t, err)
		defer file.Close()

		// Read first two lines
		verifyResult(t, file, &Line{Text: "line1"}, 6, nil)
		verifyResult(t, file, &Line{Text: "line2"}, 12, nil)
		atomicWrite(t, name, "newline1\n")
		// Because we buffer lines when file is deleted we still get line3 and line4.
		verifyResult(t, file, &Line{Text: "line3"}, 18, nil)
		verifyResult(t, file, &Line{Text: "line4"}, 24, nil)
		verifyResult(t, file, nil, 24, io.EOF)
		require.NoError(t, file.Wait(t.Context()))
		verifyResult(t, file, &Line{Text: "newline1"}, 9, nil)
	})

	t.Run("UTF-16LE", func(t *testing.T) {
		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: "testdata/mssql.log",
			Encoding: "UTF-16LE",
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "2025-03-11 11:11:02.58 Server      Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) "}, 180, nil)
		verifyResult(t, file, &Line{Text: "	Sep 24 2019 13:48:23 "}, 228, nil)
		verifyResult(t, file, &Line{Text: "	Copyright (C) 2019 Microsoft Corporation"}, 314, nil)
		verifyResult(t, file, &Line{Text: "	Enterprise Edition (64-bit) on Windows Server 2022 Standard 10.0 <X64> (Build 20348: ) (Hypervisor)"}, 518, nil)
		verifyResult(t, file, &Line{Text: ""}, 522, nil)
		verifyResult(t, file, &Line{Text: "2025-03-11 11:11:02.71 Server      UTC adjustment: 1:00"}, 636, nil)
		verifyResult(t, file, &Line{Text: "2025-03-11 11:11:02.71 Server      (c) Microsoft Corporation."}, 762, nil)
		verifyResult(t, file, &Line{Text: "2025-03-11 11:11:02.72 Server      All rights reserved."}, 876, nil)
	})

	t.Run("should detect UTF-16LE encoding from BOM", func(t *testing.T) {
		enc := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder()
		encoded, err := enc.String("Hello, 世界\r\n")
		require.NoError(t, err)
		name := createFile(t, "utf-16LE", encoded)
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			// We are setting UTF8 here but still expect to decode the file using UTF-16LE
			Encoding: "UTF-8",
		})
		require.NoError(t, err)

		verifyResult(t, file, &Line{Text: "Hello, 世界"}, 24, nil)
		file.Close()

		enc = unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder()
		encoded, err = enc.String("newline\r\n")
		require.NoError(t, err)
		appendToFile(t, name, encoded)

		// Reopen file from last offset to make sure it handles that.
		file, err = NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			// We are setting UTF-8 here but still expect to decode the file using UTF-16LE
			Encoding: "UTF-8",
			Offset:   24,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "newline"}, 42, nil)
	})

	t.Run("should detect UTF-16BE encoding from BOM", func(t *testing.T) {
		enc := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder()
		encoded, err := enc.String("Hello, 世界\r\n")
		require.NoError(t, err)
		name := createFile(t, "utf-16LE", encoded)
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			// We are setting UTF-8 here but still expect to decode the file using UTF-16LE
			Encoding: "UTF-8",
		})
		require.NoError(t, err)

		verifyResult(t, file, &Line{Text: "Hello, 世界"}, 24, nil)
		file.Close()

		enc = unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewEncoder()
		encoded, err = enc.String("newline\r\n")
		require.NoError(t, err)
		appendToFile(t, name, encoded)

		// Reopen file from last offset.
		file, err = NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			// We are setting UTF-8 here but still expect to decode the file using UTF-16LE
			Encoding: "UTF-8",
			Offset:   24,
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "newline"}, 42, nil)
	})

	t.Run("should detect UTF-8 encoding from BOM", func(t *testing.T) {
		bytes := []byte("Hello, 世界\r\n")

		name := createFile(t, "utf-8", string(append(bomUTF8Bytes, bytes...)))
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: name,
			Encoding: "UTF-16",
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "Hello, 世界"}, 18, nil)
	})

	var (
		utf8offsets  = [3]int64{6, 12, 18}
		utf16offsets = [3]int64{14, 26, 38}
	)

	var (
		nopEncoder        = encoding.Nop.NewEncoder()
		utf16beEncoder    = unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewEncoder()
		utf16beBOMEncoder = unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder()
		utf16leEncoder    = unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder()
		utf16leBOMEncoder = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder()
	)

	t.Run("read gzip", func(t *testing.T) {
		compressionTest(t, "plain", "gz", nopEncoder, utf8offsets)
		compressionTest(t, "utf-16be", "gz", utf16beBOMEncoder, utf16offsets)
		compressionTest(t, "utf-16le", "gz", utf16leBOMEncoder, utf16offsets)
	})

	t.Run("read zlib", func(t *testing.T) {
		compressionTest(t, "plain", "z", nopEncoder, utf8offsets)
		compressionTest(t, "utf-16be", "z", utf16beBOMEncoder, utf16offsets)
		compressionTest(t, "utf-16le", "z", utf16leBOMEncoder, utf16offsets)
	})

	t.Run("start from end", func(t *testing.T) {
		startFromEndTest(t, "utf-8", nopEncoder, nopEncoder, false, 0, []Line{{Text: "line3"}}, []int64{18})
		startFromEndTest(t, "utf-16be", utf16beBOMEncoder, utf16beEncoder, false, 0, []Line{{Text: "line3"}}, []int64{38})
		startFromEndTest(t, "utf-16le", utf16leBOMEncoder, utf16leEncoder, false, 0, []Line{{Text: "line3"}}, []int64{38})
	})

	t.Run("start from end with start offset", func(t *testing.T) {
		startFromEndTest(t, "utf-8", nopEncoder, nopEncoder, false, 6, []Line{
			{Text: "line2"},
			{Text: "line3"},
		}, []int64{12, 18})
		startFromEndTest(t, "utf-8-cr", nopEncoder, nopEncoder, true, 7, []Line{
			{Text: "line2"},
			{Text: "line3"},
		}, []int64{14, 21})
		startFromEndTest(t, "utf-16be", utf16beBOMEncoder, utf16beEncoder, false, 14, []Line{
			{Text: "line2"},
			{Text: "line3"},
		}, []int64{26, 38})
		startFromEndTest(t, "utf-16be-cr", utf16beBOMEncoder, utf16beEncoder, true, 16, []Line{
			{Text: "line2"},
			{Text: "line3"},
		}, []int64{30, 44})
		startFromEndTest(t, "utf-16le", utf16leBOMEncoder, utf16leEncoder, false, 14, []Line{
			{Text: "line2"},
			{Text: "line3"},
		}, []int64{26, 38})
		startFromEndTest(t, "utf-16le", utf16leBOMEncoder, utf16leEncoder, true, 16, []Line{
			{Text: "line2"},
			{Text: "line3"},
		}, []int64{30, 44})
	})
}

func compressionTest(t *testing.T, name, compression string, enc *encoding.Encoder, offsets [3]int64) {
	t.Run(name, func(t *testing.T) {
		content, err := enc.String("line1\nline2\nline3\n")
		require.NoError(t, err)

		fileName := createCompressedFile(t, name, compression, strings.NewReader(content))
		defer removeFile(t, fileName)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: fileName,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
			Compression: compression,
		})
		require.NoError(t, err)

		verifyResult(t, file, &Line{Text: "line1"}, offsets[0], nil)
		verifyResult(t, file, &Line{Text: "line2"}, offsets[1], nil)
		verifyResult(t, file, &Line{Text: "line3"}, offsets[2], nil)
		verifyResult(t, file, nil, offsets[2], io.EOF)
		require.NoError(t, file.Close())

		file, err = NewFile(logging.NewSlogNop(), &Config{
			Filename: fileName,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
			Compression: compression,
			Offset:      offsets[0],
		})
		require.NoError(t, err)
		defer file.Close()

		verifyResult(t, file, &Line{Text: "line2"}, offsets[1], nil)
		verifyResult(t, file, &Line{Text: "line3"}, offsets[2], nil)
		verifyResult(t, file, nil, offsets[2], io.EOF)

		// Starting from the end isn't supported for compressed files, so the file is read from the start.
		fromEnd, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: fileName,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
			Compression:  compression,
			StartFromEnd: true,
		})
		require.NoError(t, err)
		defer fromEnd.Close()

		verifyResult(t, fromEnd, &Line{Text: "line1"}, offsets[0], nil)
		verifyResult(t, fromEnd, &Line{Text: "line2"}, offsets[1], nil)
		verifyResult(t, fromEnd, &Line{Text: "line3"}, offsets[2], nil)
		verifyResult(t, fromEnd, nil, offsets[2], io.EOF)

		// An offset past the decompressed data means the file was already read, so opening it
		// succeeds and there is nothing left to read.
		past, err := NewFile(logging.NewSlogNop(), &Config{
			Filename: fileName,
			WatcherConfig: WatcherConfig{
				MinPollFrequency: 50 * time.Millisecond,
				MaxPollFrequency: 50 * time.Millisecond,
			},
			Compression: compression,
			Offset:      offsets[2] + 100,
		})
		require.NoError(t, err)
		defer past.Close()

		verifyResult(t, past, nil, offsets[2]+100, io.EOF)
	})
}

func startFromEndTest(t *testing.T, name string, encoder, appendEncoder *encoding.Encoder, useCR bool, offset int64, expected []Line, expectedOffsets []int64) {
	verify := func(t *testing.T, f *File, line *Line, expectedOffset int64) {
		t.Helper()
		for {
			got, err := f.Next()
			if errors.Is(err, io.EOF) {
				require.NoError(t, f.Wait(t.Context()))
				continue
			}

			require.Equal(t, line.Text, got.Text)
			require.Equal(t, expectedOffset, f.Offset())
			return
		}
	}

	t.Run(name, func(t *testing.T) {
		var (
			content string
			err     error
		)

		if useCR {
			content, err = encoder.String("line1\r\nline2\r\n")
		} else {
			content, err = encoder.String("line1\nline2\n")
		}
		require.NoError(t, err)

		var toAppend string

		if useCR {
			toAppend, err = appendEncoder.String("line3\r\n")
		} else {
			toAppend, err = appendEncoder.String("line3\n")
		}
		require.NoError(t, err)

		name := createFile(t, name, content)
		defer removeFile(t, name)

		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename:     name,
			Offset:       offset,
			StartFromEnd: true,
		})
		require.NoError(t, err)
		defer file.Close()

		appendToFile(t, name, toAppend)

		for i, line := range expected {
			verify(t, file, &line, expectedOffsets[i])
		}
	})
}

func createFile(tb testing.TB, name, content string) string {
	path := tb.TempDir() + "/" + name
	require.NoError(tb, os.WriteFile(path, []byte(content), 0600))
	return path
}

func appendToFile(t *testing.T, name, content string) {
	f, err := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	defer f.Close()
	_, err = f.WriteString(content)
	require.NoError(t, err)
}

func truncateFile(t *testing.T, name, content string) {
	f, err := os.OpenFile(name, os.O_TRUNC|os.O_WRONLY, 0600)
	require.NoError(t, err)
	defer f.Close()
	_, err = f.WriteString(content)
	require.NoError(t, err)
}

func removeFile(tb testing.TB, name string) {
	require.NoError(tb, os.Remove(name))
}

func rotateFile(t *testing.T, name, newContent string) {
	removeFile(t, name)
	// Create new file with same name
	require.NoError(t, os.WriteFile(name, []byte(newContent), 0600))
}

func createCompressedFile(t *testing.T, name, compression string, reader io.Reader) string {
	path := t.TempDir() + "/" + name
	f, err := os.Create(path)
	require.NoError(t, err)

	var (
		writer io.WriteCloser
	)

	switch compression {
	case "gz":
		writer = gzip.NewWriter(f)
	case "z":
		writer = zlib.NewWriter(f)
	case "bz2":
		// go std lib to not provide writer for bzip2.
		t.Fatalf("bz2 unimplemented")
	default:
		writer = f
	}

	_, err = io.Copy(writer, reader)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	// NOTE: if we did not provide a compression file is used as
	// writer and we already closed it on the line above.
	if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		require.NoError(t, err)
	}
	return path
}

func verifyResult(t *testing.T, f *File, expectedLine *Line, expectedOffset int64, expectedErr error) {
	t.Helper()
	line, err := f.Next()
	require.ErrorIs(t, err, expectedErr)
	if expectedLine == nil {
		require.Nil(t, line)
	} else {
		require.Equal(t, expectedLine.Text, line.Text)
	}
	require.Equal(t, expectedOffset, f.Offset())
}

var benchLine *Line

func BenchmarkFile(b *testing.B) {
	// we create a file with 1000 lines and each line is 500 bytes.
	line := bytes.Repeat([]byte{'a'}, 500)
	lines := strings.Repeat(string(line)+"\n", 1000)
	name := createFile(b, "benchfile", lines)
	defer removeFile(b, name)

	b.ReportAllocs()

	for b.Loop() {
		file, err := NewFile(logging.NewSlogNop(), &Config{
			Filename:      name,
			WatcherConfig: WatcherConfig{},
		})
		require.NoError(b, err)
		for {
			var err error
			benchLine, err = file.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(b, err)
		}

		file.Close()
	}
}

func TestFilePreExtendedNulTail(t *testing.T) {
	const blockSize = 4 * 1024 * 1024

	name := createFile(t, "preextended", "")
	defer removeFile(t, name)

	writer, err := os.OpenFile(name, os.O_RDWR, 0o644)
	require.NoError(t, err)
	defer writer.Close()

	require.NoError(t, writer.Truncate(blockSize))
	_, err = writer.WriteAt([]byte("line1\n"), 0)
	require.NoError(t, err)

	file, err := NewFile(logging.NewSlogNop(), &Config{
		Filename:    name,
		MaxLineSize: 1024 * 1024,
		WatcherConfig: WatcherConfig{
			MinPollFrequency: 10 * time.Millisecond,
			MaxPollFrequency: 10 * time.Millisecond,
		},
	})
	require.NoError(t, err)
	defer file.Close()

	verifyResult(t, file, &Line{Text: "line1"}, 6, nil)
	verifyResult(t, file, nil, 6, io.EOF)

	// Write in place into the pre-allocated NUL region without changing file size.
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- file.Wait(t.Context())
	}()

	_, err = writer.WriteAt([]byte("line2\n"), 6)
	require.NoError(t, err)

	select {
	case err := <-waitDone:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-place write into pre-extended file")
	}

	verifyResult(t, file, &Line{Text: "line2"}, 12, nil)
	verifyResult(t, file, nil, 12, io.EOF)

	// Truncating the unused NUL tail down to the written length should not
	// trigger a full-file re-read; subsequent appends continue from offset 12.
	require.NoError(t, writer.Truncate(12))

	waitDone = make(chan error, 1)
	go func() {
		waitDone <- file.Wait(t.Context())
	}()

	_, err = writer.WriteAt([]byte("line3\n"), 12)
	require.NoError(t, err)

	select {
	case err := <-waitDone:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for append after trailing NUL truncation")
	}

	verifyResult(t, file, &Line{Text: "line3"}, 18, nil)
	verifyResult(t, file, nil, 18, io.EOF)
}
