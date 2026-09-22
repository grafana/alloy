//go:build unix

package reporter

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/google/pprof/profile"
	"github.com/grafana/alloy/internal/component/pyroscope/ebpf/discovery"
	"github.com/klauspost/compress/gzip"
	"go.opentelemetry.io/ebpf-profiler/libpf"
	"go.opentelemetry.io/ebpf-profiler/reporter/samples"
)

const cpuProfileType = "cpu"

var (
	gzipWriterPool = sync.Pool{
		New: func() any {
			res, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			if err != nil {
				panic(err)
			}
			return res
		},
	}
)

type BuildersOptions struct {
	TimeNanos     int64
	DurationNanos int64
	SampleRate    int64
	PerPIDProfile bool
	ProfileType   *samples.TypeMetadata
}

type builderHashKey struct {
	labelsHash uint64
	pid        uint32
}

type ProfileBuilders struct {
	Builders map[builderHashKey]*ProfileBuilder
	opt      BuildersOptions

	samples   batch[profile.Sample]
	functions batch[profile.Function]
	locations batch[profile.Location]
}

func NewProfileBuilders(options BuildersOptions) *ProfileBuilders {
	return &ProfileBuilders{Builders: make(map[builderHashKey]*ProfileBuilder), opt: options}
}

func (b *ProfileBuilders) BuilderForSample(
	target *discovery.Target,
	pid uint32,
) (*ProfileBuilder, error) {

	labelsHash, _ := target.Labels()

	k := builderHashKey{labelsHash: labelsHash}
	if b.opt.PerPIDProfile {
		k.pid = pid
	}
	res := b.Builders[k]
	if res != nil {
		return res, nil
	}

	var sampleType []*profile.ValueType
	var periodType *profile.ValueType
	var period int64
	if len(b.opt.ProfileType.SampleTypes) != 1 {
		return nil, fmt.Errorf("unsupported profile sample types %v", b.opt.ProfileType.SampleTypes)
	}
	sampleTypeName := b.opt.ProfileType.SampleTypes[0].Type
	switch sampleTypeName {
	case "off_cpu":
		sampleType = []*profile.ValueType{{Type: "offcpu", Unit: "nanoseconds"}}
		period = 1
	case "events":
		sampleType = []*profile.ValueType{{Type: "uprobe", Unit: "count"}}
		periodType = &profile.ValueType{Type: "uprobe", Unit: "count"}
		period = 1
	case "samples":
		sampleType = []*profile.ValueType{{Type: cpuProfileType, Unit: "nanoseconds"}}
		periodType = &profile.ValueType{Type: cpuProfileType, Unit: "nanoseconds"}
		period = time.Second.Nanoseconds() / b.opt.SampleRate
	default:
		return nil, fmt.Errorf("unsupported profile sample type %q", sampleTypeName)
	}
	builder := &ProfileBuilder{
		p:            b,
		locations:    make(map[locationsKey]*profile.Location),
		functions:    make(map[functionsKey]*profile.Function),
		mappings:     make(map[mappingKey]*profile.Mapping),
		fakeMappings: make(map[libpf.FrameType]*profile.Mapping),
		Target:       target,
		Profile: &profile.Profile{
			SampleType:    sampleType,
			Period:        period,
			PeriodType:    periodType,
			TimeNanos:     b.opt.TimeNanos,
			DurationNanos: b.opt.DurationNanos,
		},
	}
	res = builder
	b.Builders[k] = res
	return res, nil
}

type functionsKey struct {
	name libpf.String
	file libpf.String
}

type locationsKey struct {
	mappingId uint64
	addr      libpf.AddressOrLineno
	name      libpf.String
	line      libpf.SourceLineno
}
type mappingKey struct {
	Start libpf.Address
	File  libpf.FrameMappingFile
}

type ProfileBuilder struct {
	p *ProfileBuilders

	locations map[locationsKey]*profile.Location
	functions map[functionsKey]*profile.Function
	mappings  map[mappingKey]*profile.Mapping
	// Symbolization flags are per mapping, so frames without a real mapping are split by type
	// to keep e.g. one unsymbolized kernel frame from clearing HasFunctions for python frames.
	fakeMappings map[libpf.FrameType]*profile.Mapping

	Profile *profile.Profile
	Target  *discovery.Target

	commMapping *profile.Mapping
}

func (p *ProfileBuilder) FakeMapping(frameType libpf.FrameType) *profile.Mapping {
	if m, ok := p.fakeMappings[frameType]; ok {
		return m
	}
	m := p.newFakeMapping()
	p.fakeMappings[frameType] = m
	return m
}

func (p *ProfileBuilder) newFakeMapping() *profile.Mapping {
	m := &profile.Mapping{
		ID: uint64(len(p.Profile.Mapping) + 1),
	}
	p.Profile.Mapping = append(p.Profile.Mapping, m)
	return m
}

func (p *ProfileBuilder) CommLocation(comm string) *profile.Location {
	if p.commMapping == nil {
		p.commMapping = p.newFakeMapping()
	}
	commInterned := libpf.Intern(comm)
	loc, fresh := p.Location(p.commMapping, 0, commInterned, 0)
	if fresh {
		loc.Mapping = p.commMapping
		loc.Line = []profile.Line{{
			Function: p.Function(commInterned, libpf.Intern("")),
		}}
	}
	return loc
}

func (p *ProfileBuilder) Mapping(
	start libpf.Address,
	file libpf.FrameMappingFile,
) (*profile.Mapping, bool) {

	k := mappingKey{
		Start: start,
		File:  file,
	}
	if tmpMappingIndex, exists := p.mappings[k]; exists {
		return tmpMappingIndex, false
	}
	mid := uint64(len(p.Profile.Mapping) + 1)
	mapping := &profile.Mapping{
		ID: mid,
	}
	p.mappings[k] = mapping
	p.Profile.Mapping = append(p.Profile.Mapping, mapping)
	return mapping, true
}

func (p *ProfileBuilder) Function(function, file libpf.String) *profile.Function {
	k := functionsKey{name: function, file: file}
	f, ok := p.functions[k]
	if ok {
		return f
	}

	id := uint64(len(p.Profile.Function) + 1)
	f = p.p.functions.pop()
	f.ID = id
	f.Name = function.String()
	f.Filename = file.String()

	p.Profile.Function = append(p.Profile.Function, f)
	p.functions[k] = f
	return f
}

func (p *ProfileBuilder) Write(dst io.Writer) (int64, error) {
	p.setSymbolizationFlags()
	gzipWriter := gzipWriterPool.Get().(*gzip.Writer)
	gzipWriter.Reset(dst)
	defer func() {
		gzipWriter.Reset(io.Discard)
		gzipWriterPool.Put(gzipWriter)
	}()
	err := p.Profile.WriteUncompressed(gzipWriter)
	if err != nil {
		return 0, fmt.Errorf("ebpf profile encode %w", err)
	}
	err = gzipWriter.Close()
	if err != nil {
		return 0, fmt.Errorf("ebpf profile encode %w", err)
	}
	return 0, nil
}

// Pyroscope zeroes addresses in HasFunctions mappings, so the flag must hold for every location.
func (p *ProfileBuilder) setSymbolizationFlags() {
	for _, loc := range p.Profile.Location {
		loc.Mapping.HasFunctions, loc.Mapping.HasLineNumbers = true, true
	}
	for _, loc := range p.Profile.Location {
		if len(loc.Line) == 0 {
			loc.Mapping.HasFunctions, loc.Mapping.HasLineNumbers = false, false
		}
		for _, l := range loc.Line {
			if l.Line == 0 {
				loc.Mapping.HasLineNumbers = false
			}
		}
	}
}

func (p *ProfileBuilder) NewSample(locSize int) *profile.Sample {
	sample := p.p.samples.pop()
	sample.Value = []int64{0}
	sample.Location = make([]*profile.Location, 0, locSize)
	p.Profile.Sample = append(p.Profile.Sample, sample)
	return sample
}

func (p *ProfileBuilder) AddValue(v int64, sample *profile.Sample) {
	sample.Value[0] += v * p.Profile.Period
}

func (p *ProfileBuilder) Location(m *profile.Mapping, addr libpf.AddressOrLineno, name libpf.String, line libpf.SourceLineno) (*profile.Location, bool) {
	key := locationsKey{
		mappingId: m.ID,
		addr:      addr,
		name:      name,
		line:      line,
	}
	loc, ok := p.locations[key]
	if ok {
		return loc, false
	}
	loc = p.p.locations.pop()
	loc.ID = uint64(len(p.Profile.Location) + 1)
	p.locations[key] = loc
	p.Profile.Location = append(p.Profile.Location, loc)
	return loc, true
}

type batch[T any] struct {
	items []T
}

func (b *batch[T]) pop() *T {
	if len(b.items) == 0 {
		b.items = make([]T, 128)
	}
	res := &b.items[0]
	b.items = b.items[1:]
	return res
}
