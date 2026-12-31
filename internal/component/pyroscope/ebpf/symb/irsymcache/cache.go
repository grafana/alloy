//go:build unix

package irsymcache

import (
	"debug/elf"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	lru "github.com/elastic/go-freelru"

	"go.opentelemetry.io/ebpf-profiler/libpf"
	"go.opentelemetry.io/ebpf-profiler/process"
	"go.opentelemetry.io/ebpf-profiler/reporter"
)

var errUnknownFile = errors.New("unknown file")
var errPEExecutable = errors.New("PE executable")
var vdsoPathName = libpf.Intern(process.VdsoPathName)

type cachedMarker int

var cached cachedMarker = 1
var noTable cachedMarker = 2

type Table interface {
	Lookup(addr uint64) (SourceInfo, error)
	Close()
}

type TableFactory interface {
	ConvertTable(src *os.File, dst *os.File) error
	OpenTable(path string) (Table, error)
	Name() string
}

func NewTableFactory() TableFactory {
	return TableTableFactory{}
}

var _ reporter.ExecutableReporter = (*Resolver)(nil)

type Resolver struct {
	f        TableFactory
	cacheDir string
	cache    *lru.SyncedLRU[libpf.FileID, cachedMarker]
	jobs     chan convertJob
	wg       sync.WaitGroup
	logger   *slog.Logger

	mutex    sync.Mutex
	tables   map[libpf.FileID]Table
	shutdown chan struct{}
}

func (c *Resolver) ReportExecutable(md *reporter.ExecutableMetadata) {
	if md.MappingFile == (libpf.FrameMappingFile{}) {
		return
	}
	m := md.MappingFile.Value()
	if c.ExecutableKnown(m.FileID) {
		return
	}
	_ = c.ObserveExecutable(m.FileID, md)
}

func (c *Resolver) Cleanup() {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	for _, table := range c.tables {
		table.Close()
	}
	clear(c.tables)
}

type convertJob struct {
	src *os.File
	dst *os.File

	result chan error
}

type Options struct {
	Path        string
	SizeEntries uint32
}

func NewFSCache(logger *slog.Logger, impl TableFactory, opt Options) (*Resolver, error) {
	logger.Debug("irsymtab", "path", opt.Path, "size", opt.SizeEntries)

	shutdown := make(chan struct{})
	res := &Resolver{
		f:        impl,
		cacheDir: opt.Path,
		jobs:     make(chan convertJob, 1),
		shutdown: shutdown,
		tables:   make(map[libpf.FileID]Table),
		logger:   logger,
	}
	res.cacheDir = filepath.Join(res.cacheDir, impl.Name())

	if err := os.MkdirAll(res.cacheDir, 0o700); err != nil {
		return nil, err
	}

	cache, err := lru.NewSynced[libpf.FileID, cachedMarker](
		opt.SizeEntries,
		func(id libpf.FileID,
		) uint32 {

			return id.Hash32()
		})
	cache.SetOnEvict(func(id libpf.FileID, marker cachedMarker) {
		if marker == noTable {
			return
		}
		// Close and remove the memory-mapped table to prevent memory leak
		res.mutex.Lock()
		if table, ok := res.tables[id]; ok {
			table.Close()
			delete(res.tables, id)
		}
		res.mutex.Unlock()

		filePath := res.tableFilePath(id)
		res.logger.Debug("symbcache evicting", "file", filePath)
		if err = os.Remove(filePath); err != nil {
			res.logger.Error("symbcache eviction error", "err", err)
		}
	})
	if err != nil {
		return nil, err
	}
	res.cache = cache

	err = filepath.Walk(res.cacheDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		filename := filepath.Base(path)
		id, err := FileIDFromStringNoQuotes(filename)
		if err != nil {
			return nil
		}
		id2 := id.StringNoQuotes()
		if filename != id2 {
			return nil
		}
		res.cache.Add(id, cached)
		return nil
	})
	if err != nil {
		return nil, err
	}

	res.wg.Add(1)
	go func() {
		defer res.wg.Done()
		convertLoop(res, shutdown)
	}()

	return res, nil
}

func convertLoop(res *Resolver, shutdown <-chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	for {
		select {
		case <-shutdown:
			for len(res.jobs) > 0 {
				job := <-res.jobs
				job.result <- res.convertSync(job.src, job.dst)
			}
			return
		case job := <-res.jobs:
			job.result <- res.convertSync(job.src, job.dst)
		}
	}
}

func (c *Resolver) ExecutableKnown(id libpf.FileID) bool {
	_, known := c.cache.Get(id)
	return known
}

func (c *Resolver) ObserveExecutable(fid libpf.FileID, md *reporter.ExecutableMetadata) error {
	if md.MappingFile == (libpf.FrameMappingFile{}) {
		return fmt.Errorf("invalid mapping file")
	}
	if md.MappingFile.Value().FileName == vdsoPathName {
		c.cache.Add(fid, noTable)
		return nil
	}
	pid := md.Process.PID()
	t1 := time.Now()
	err := c.convert(fid, md)
	if err == errPEExecutable {
		c.cache.Add(fid, noTable)
		return nil
	}
	duration := time.Since(t1)
	if err != nil {
		c.cache.Add(fid, noTable)
		if !errors.Is(err, syscall.ESRCH) && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, elf.ErrNoSymbols) {
			c.logger.Error("conversion failed",
				"fid", fid.StringNoQuotes(), "elf", md.MappingFile.Value().FileName.String(),
				"pid", pid, "duration", duration, "err", err)
		} else {
			c.logger.Debug("conversion failed",
				"fid", fid.StringNoQuotes(), "elf", md.MappingFile.Value().FileName.String(),
				"pid", pid, "duration", duration, "err", err)
		}
	} else {
		c.logger.Debug("converted",
			"fid", fid.StringNoQuotes(), "elf", md.MappingFile.Value().FileName.String(),
			"pid", pid, "duration", duration)
	}
	return err
}

func (c *Resolver) convert(
	fid libpf.FileID,
	md *reporter.ExecutableMetadata,
) error {

	var err error
	var dst *os.File
	var src *os.File

	tableFilePath := c.tableFilePath(fid)
	info, err := os.Stat(tableFilePath)
	if err == nil && info != nil {
		return nil
	}

	if md.DebuglinkFileName != "" {
		src, err = os.Open(md.DebuglinkFileName)
		if err != nil {
			c.logger.Debug("open debug file failed", "err", err)
		} else {
			defer src.Close()
		}
	}
	if src == nil {
		mf, err := md.Process.OpenMappingFile(md.Mapping)
		if err != nil {
			return err
		}
		defer mf.Close()
		src, _ = mf.(*os.File)
	}
	if src == nil {
		return errors.New("failed to open elf os file")
	}

	// PE images can be symbolized by the .NET interpreter without an ELF table.
	isPE, err := isPEExecutable(src)
	if err != nil {
		return err
	}
	if isPE {
		return errPEExecutable
	}

	dst, err = os.Create(tableFilePath)
	if err != nil {
		return err
	}
	defer dst.Close()

	err = c.convertAsync(src, dst)

	if err != nil {
		_ = os.Remove(tableFilePath)
		return err
	}
	c.cache.Add(fid, cached)
	return nil
}

// isPEExecutable checks the image headers. .NET ReadyToRun images can use
// runtime-specific COFF machine values.
func isPEExecutable(src *os.File) (bool, error) {
	var dosHeader [64]byte
	if _, err := src.ReadAt(dosHeader[:], 0); err != nil {
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		return false, err
	}
	if string(dosHeader[:2]) != "MZ" {
		return false, nil
	}
	peOffset := binary.LittleEndian.Uint32(dosHeader[0x3c:])
	if peOffset < uint32(len(dosHeader)) {
		return false, nil
	}

	// The PE signature is followed by the 20-byte COFF header and the
	// optional header. Executable images must have an optional header.
	const optionalOffset = 4 + 20
	var header [optionalOffset + 2]byte
	if _, err := src.ReadAt(header[:], int64(peOffset)); err != nil {
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		return false, err
	}
	if string(header[:4]) != "PE\x00\x00" {
		return false, nil
	}
	coff := header[4:optionalOffset]
	optionalSize := binary.LittleEndian.Uint16(coff[16:18])
	characteristics := binary.LittleEndian.Uint16(coff[18:20])
	if characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 {
		return false, nil
	}

	// The fixed fields precede the variable-length data directory array.
	var minOptionalSize uint16
	switch binary.LittleEndian.Uint16(header[optionalOffset:]) {
	case 0x10b: // PE32
		minOptionalSize = 96
	case 0x20b: // PE32+
		minOptionalSize = 112
	default:
		return false, nil
	}
	if optionalSize < minOptionalSize {
		return false, nil
	}
	info, err := src.Stat()
	if err != nil {
		return false, err
	}
	return int64(peOffset)+optionalOffset+int64(optionalSize) <= info.Size(), nil
}

func (c *Resolver) convertAsync(src, dst *os.File) error {
	job := convertJob{src: src, dst: dst, result: make(chan error)}
	c.jobs <- job
	return <-job.result
}

func (c *Resolver) convertSync(src, dst *os.File) error {
	return c.f.ConvertTable(src, dst)
}

func (c *Resolver) tableFilePath(fid libpf.FileID) string {
	return filepath.Join(c.cacheDir, fid.StringNoQuotes())
}

func (c *Resolver) ResolveAddress(
	fid libpf.FileID,
	addr uint64,
) (SourceInfo, error) {

	v, known := c.cache.Get(fid)
	if !known || v == noTable {
		return SourceInfo{}, errUnknownFile
	}

	c.mutex.Lock()
	t, ok := c.tables[fid]
	if ok {
		si, err := t.Lookup(addr)
		c.mutex.Unlock()
		return si, err
	}
	path := c.tableFilePath(fid)
	t, err := c.f.OpenTable(path)
	if err != nil {
		c.mutex.Unlock()
		_ = os.Remove(path)
		c.cache.Remove(fid)
		return SourceInfo{}, err
	}
	c.tables[fid] = t
	si, err := t.Lookup(addr)
	c.mutex.Unlock()
	return si, err
}

func (c *Resolver) Close() error {
	c.mutex.Lock()
	if c.shutdown != nil {
		close(c.shutdown)
		c.shutdown = nil
	}
	c.mutex.Unlock()

	c.wg.Wait()

	c.mutex.Lock()
	defer c.mutex.Unlock()

	for _, table := range c.tables {
		table.Close()
	}
	clear(c.tables)
	return nil
}

func FileIDFromStringNoQuotes(s string) (libpf.FileID, error) {
	return libpf.FileIDFromString(s)
}
