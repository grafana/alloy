//go:build unix

package irsymcache

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"github.com/grafana/pyroscope/lidia"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/ebpf-profiler/libpf"
	"go.opentelemetry.io/ebpf-profiler/libpf/basehash"
	"go.opentelemetry.io/ebpf-profiler/process"
	"go.opentelemetry.io/ebpf-profiler/reporter"
)

var tf = TableTableFactory{[]lidia.Option{
	lidia.WithFiles(), lidia.WithLines(), lidia.WithCRC(),
}}

func TestNewFSCache(t *testing.T) {
	tmpDir := t.TempDir()

	tests := []struct {
		name    string
		opt     Options
		wantErr bool
	}{
		{
			name: "valid options",
			opt: Options{
				Path:        tmpDir,
				SizeEntries: 1000,
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolver, err := NewFSCache(slog.New(slog.DiscardHandler), tf, tt.opt)

			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, resolver)
			} else {
				require.NoError(t, err)
				assert.NotNil(t, resolver)

				err = resolver.Close()
				require.NoError(t, err)
			}
		})
	}
}

const testLibcFIle = "../testdata/64b17fbac799e68da7ebd9985ddf9b5cb375e6.debug"

func TestResolver_ResolveAddress(t *testing.T) {
	type observe struct {
		filepath    string
		fid         libpf.FileID
		expectedErr string
	}
	type lookup struct {
		fid         libpf.FileID
		addr        uint64
		expectedRes SourceInfo
		expectedErr error
	}
	tests := []struct {
		name      string
		cacheSize uint32
		observes  []observe
		lookups   []lookup
	}{
		{
			name:      "successful lookup",
			cacheSize: 1024,
			observes: []observe{
				{
					filepath: testLibcFIle,
					fid:      testFileId(456),
				},
			},
			lookups: []lookup{
				{
					fid:  testFileId(456),
					addr: 0x9cbb0,
					expectedRes: SourceInfo{
						FunctionName: libpf.Intern("pthread_create@@GLIBC_2.34"),
					},
				},
			},
		},
		{
			name:      "unknown file",
			cacheSize: 1024,
			lookups: []lookup{
				{
					fid:         testFileId(456),
					addr:        0x9cbb0,
					expectedErr: errUnknownFile,
				},
			},
		},
		{
			name:      "eviction ",
			cacheSize: 1,
			observes: []observe{
				{
					filepath: testLibcFIle,
					fid:      testFileId(456),
				},
				{
					filepath: testLibcFIle,
					fid:      testFileId(4242),
				},
			},
			lookups: []lookup{
				{
					fid:         testFileId(456),
					addr:        0x9cbb0,
					expectedErr: errUnknownFile,
				},
				{
					fid:  testFileId(4242),
					addr: 0x9cbb0,
					expectedRes: SourceInfo{
						FunctionName: libpf.Intern("pthread_create@@GLIBC_2.34"),
					},
				},
			},
		},
		{
			name:      "errored",
			cacheSize: 1024,
			observes: []observe{
				{
					filepath:    "unknown/file/path/that/should/fail",
					fid:         testFileId(456),
					expectedErr: "no such file or directory",
				},
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Log(dir)
			resolver, err := NewFSCache(slog.New(slog.DiscardHandler), tf, Options{
				Path:        dir,
				SizeEntries: tt.cacheSize,
			})
			require.NoError(t, err)

			for _, o := range tt.observes {
				md := testElfRef(o.filepath)

				err = resolver.ObserveExecutable(o.fid, md)
				if o.expectedErr != "" {
					require.Error(t, err)
					assert.Contains(t, err.Error(), o.expectedErr)
					v, ok := resolver.cache.Get(o.fid)
					assert.True(t, ok)
					assert.Equal(t, noTable, v)
				} else {
					require.NoError(t, err)
					v, ok := resolver.cache.Get(o.fid)
					assert.True(t, ok)
					assert.NotEqual(t, noTable, v)
				}
			}
			for _, l := range tt.lookups {
				var results SourceInfo
				results, err = resolver.ResolveAddress(l.fid, l.addr)
				t.Logf("resolve %s %x = %+v, %+v", l.fid.StringNoQuotes(), l.addr, results, err)
				if l.expectedErr != nil {
					require.Error(t, err)
					assert.Equal(t, l.expectedErr.Error(), err.Error())
				} else {
					require.NoError(t, err)
					assert.Equal(t, l.expectedRes, results)
				}
			}
			err = resolver.Close()
			require.NoError(t, err)
		})
	}
}

func TestResolver_ObserveExecutableFormats(t *testing.T) {
	dosHeader := [128]byte{'M', 'Z', 0x90}
	binary.LittleEndian.PutUint32(dosHeader[0x3c:], uint32(len(dosHeader)))
	peImage := func(magic, optionalSize uint16) []byte {
		var executable bytes.Buffer
		executable.Write(dosHeader[:])
		executable.WriteString("PE\x00\x00")
		require.NoError(t, binary.Write(&executable, binary.LittleEndian, pe.FileHeader{
			Machine:              0xd11d, // .NET ReadyToRun ARM64.
			SizeOfOptionalHeader: optionalSize,
			Characteristics:      pe.IMAGE_FILE_EXECUTABLE_IMAGE,
		}))
		optionalHeader := make([]byte, optionalSize)
		binary.LittleEndian.PutUint16(optionalHeader, magic)
		executable.Write(optionalHeader)
		return executable.Bytes()
	}
	pe64 := peImage(0x20b, 240)
	optionalOffset := len(dosHeader) + len("PE\x00\x00") + binary.Size(pe.FileHeader{})
	malformedELF := [16]byte{0x7f, 'E', 'L', 'F', 0, 1, 1} // Invalid ELF class.

	for _, tc := range []struct {
		name       string
		path       string
		data       []byte
		wantErr    string
		wantIOErr  error
		blockCache bool
	}{
		{name: "vDSO", path: process.VdsoPathName},
		{name: "PE executable", data: pe64},
		{name: "PE with unavailable cache directory", data: pe64, blockCache: true},
		{name: "minimum PE32 optional header", data: peImage(0x10b, 96)},
		{name: "minimum PE32+ optional header", data: peImage(0x20b, 112)},
		{name: "undersized PE32 optional header", data: peImage(0x10b, 95), wantErr: "bad magic number"},
		{name: "undersized PE32+ optional header", data: peImage(0x20b, 111), wantErr: "bad magic number"},
		{name: "PE optional header truncated after magic", data: pe64[:optionalOffset+2], wantErr: "bad magic number"},
		{name: "PE optional header truncated by one byte", data: pe64[:len(pe64)-1], wantErr: "bad magic number"},
		{name: "DOS header only", data: dosHeader[:], wantErr: "bad magic number"},
		{name: "malformed ELF", data: malformedELF[:], wantErr: "unknown ELF class"},
		{name: "read error", wantIOErr: syscall.EISDIR},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := t.TempDir()
			if tc.path != "" {
				src = tc.path
			} else if tc.data != nil {
				src = filepath.Join(src, "executable")
				require.NoError(t, os.WriteFile(src, tc.data, 0o600))
			}

			var logs bytes.Buffer
			cacheRoot := t.TempDir()
			resolver, err := NewFSCache(slog.New(slog.NewTextHandler(&logs, nil)), tf, Options{
				Path:        cacheRoot,
				SizeEntries: 1,
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, resolver.Close()) })
			cacheDir := filepath.Join(cacheRoot, tf.Name())
			if tc.blockCache {
				require.NoError(t, os.Remove(cacheDir))
				require.NoError(t, os.WriteFile(cacheDir, nil, 0o600))
			}

			fid := testFileId(456)
			err = resolver.ObserveExecutable(fid, testElfRef(src))
			switch {
			case tc.wantErr != "":
				require.ErrorContains(t, err, tc.wantErr)
			case tc.wantIOErr != nil:
				require.ErrorIs(t, err, tc.wantIOErr)
			default:
				assert.NoError(t, err)
				assert.Empty(t, logs.String())
			}
			if tc.wantErr != "" || tc.wantIOErr != nil {
				assert.Contains(t, logs.String(), "level=ERROR msg=\"conversion failed\"")
			}
			assert.True(t, resolver.ExecutableKnown(fid))
			_, err = resolver.ResolveAddress(fid, 0)
			assert.ErrorIs(t, err, errUnknownFile)
			if !tc.blockCache {
				entries, err := os.ReadDir(cacheDir)
				require.NoError(t, err)
				assert.Empty(t, entries)
			}
		})
	}
}

func testElfRef(filepath string) (md *reporter.ExecutableMetadata) {
	m := libpf.FrameMappingFileData{
		FileID:     libpf.NewFileID(123, 2323),
		FileName:   libpf.Intern(path.Base(filepath)),
		GnuBuildID: "",
		GoBuildID:  "",
	}

	md = &reporter.ExecutableMetadata{
		MappingFile: libpf.NewFrameMappingFile(m),
		Process: &dummyProcess{
			pid:           123,
			mappings:      nil,
			mappingsError: nil,
		},
		Mapping: &process.RawMapping{
			Vaddr:      0,
			Length:     0,
			Flags:      0,
			FileOffset: 0,
			Device:     0,
			Inode:      0,
			Path:       filepath,
		},
		DebuglinkFileName: "",
	}
	return md
}

func TestResolver_Cleanup(t *testing.T) {
	tmpDir := t.TempDir()

	resolver, err := NewFSCache(slog.New(slog.DiscardHandler), tf, Options{
		Path:        tmpDir,
		SizeEntries: 1000,
	})
	require.NoError(t, err)

	md := testElfRef(testLibcFIle)
	fid := testFileId(456)
	err = resolver.ObserveExecutable(fid, md)
	require.NoError(t, err)

	resolver.Cleanup()

	assert.Empty(t, resolver.tables)

	err = resolver.Close()
	require.NoError(t, err)
}

func TestResolver_Close(t *testing.T) {
	tmpDir := t.TempDir()

	resolver, err := NewFSCache(slog.New(slog.DiscardHandler), tf, Options{
		Path:        tmpDir,
		SizeEntries: 1000,
	})
	require.NoError(t, err)

	md := testElfRef(testLibcFIle)
	fid := testFileId(456)
	err = resolver.ObserveExecutable(fid, md)
	require.NoError(t, err)

	err = resolver.Close()
	require.NoError(t, err)
	assert.Empty(t, resolver.tables)

	assert.Nil(t, resolver.shutdown)
}

func BenchmarkCache(b *testing.B) {
	resolver, err := NewFSCache(slog.New(slog.DiscardHandler), tf, Options{
		Path:        b.TempDir(),
		SizeEntries: 2048,
	})
	loop := func(b *testing.B, resolver *Resolver, fid libpf.FileID) {
		for i := 0; i < b.N; i++ {
			if resolver.ExecutableKnown(fid) {
				continue
			}
			elfRef := testElfRef(testLibcFIle)
			err = resolver.ObserveExecutable(fid, elfRef)
			if err != nil {
				b.Fatal(err)
			}
		}
	}

	require.NoError(b, err)
	fid := testFileId(456)

	elfRef := testElfRef(testLibcFIle)
	err = resolver.ObserveExecutable(fid, elfRef)
	require.NoError(b, err)
	b.ResetTimer()
	loop(b, resolver, fid)
}

func TestFileIDFromStringNoQuotes(t *testing.T) {
	testCases := []libpf.FileID{
		testFileId(0),
		testFileId(1),
		testFileId(0x123456789abcdef0),
		testFileId(0xffffffffffffffff),
		testFileId(0x8000000000000000),
		testFileId(456), // Same value used elsewhere in tests
	}

	for _, original := range testCases {
		t.Run(fmt.Sprintf("FileID_%d", original), func(t *testing.T) {
			// Convert FileID to string
			str := original.StringNoQuotes()
			require.Equal(t, 32, len(str), "StringNoQuotes should return 32-character string")

			// Parse it back
			parsed, err := FileIDFromStringNoQuotes(str)
			require.NoError(t, err)

			// Should be identical
			assert.Equal(t, original, parsed)
		})
	}

	// Test error cases
	t.Run("error_cases", func(t *testing.T) {
		errorCases := []struct {
			name  string
			input string
		}{
			{"too_short", "123456789abcdef"},
			{"too_long", "123456789abcdef0123456789abcdef012"},
			{"invalid_hex", "123456789abcdefg123456789abcdef01"},
			{"empty", ""},
		}

		for _, tc := range errorCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := FileIDFromStringNoQuotes(tc.input)
				require.Error(t, err)
			})
		}
	})
}

func TestResolveAddressEvictionDeadlock(t *testing.T) {
	resolver, err := NewFSCache(slog.New(slog.DiscardHandler), tf, Options{
		Path:        t.TempDir(),
		SizeEntries: 2, // tiny cache so every Add evicts
	})
	require.NoError(t, err)
	defer resolver.Close()

	resolver.cache.Add(testFileId(1), cached)
	resolver.cache.Add(testFileId(2), cached)

	var wg sync.WaitGroup

	// Goroutine 1: adds entries, each add evicts and locks Resolver.mutex.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := uint64(0); i < 5000; i++ {
			resolver.cache.Add(testFileId(i+100), cached)
		}
	}()

	// Goroutine 2: calls ResolveAddress which takes Resolver.mutex then cache.Get.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := uint64(0); i < 5000; i++ {
			_, _ = resolver.ResolveAddress(testFileId(i+100), 0)
		}
	}()

	wg.Wait() // hangs here if deadlocked
}

func testFileId(i uint64) libpf.FileID {
	return libpf.FileID{
		Hash128: basehash.New128(i, uint64(0)),
	}
}

func TestFileID(t *testing.T) {
	id := libpf.NewFileID(0xcafebabedeadbeef, 0xbebacaca12345678)
	quotes, err := FileIDFromStringNoQuotes(id.StringNoQuotes())
	require.NoError(t, err)
	assert.Equal(t, id, quotes)
}
