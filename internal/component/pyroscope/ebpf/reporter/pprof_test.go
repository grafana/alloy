//go:build unix

package reporter

import (
	"bytes"
	"context"
	"encoding/hex"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/pprof/profile"
	"github.com/grafana/alloy/internal/component/pyroscope"
	"github.com/grafana/alloy/internal/component/pyroscope/ebpf/discovery"
	"github.com/grafana/alloy/internal/component/pyroscope/ebpf/reporter/args"
	"github.com/grafana/alloy/internal/component/pyroscope/ebpf/symb/irsymcache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/ebpf-profiler/libpf/pfelf"

	"go.opentelemetry.io/ebpf-profiler/libpf"
	"go.opentelemetry.io/ebpf-profiler/reporter/samples"
)

var profileTypeSampling = &samples.TypeMetadata{
	SampleTypes: []samples.SampleType{{
		Type:   "samples",
		Unit:   "count",
		Period: &samples.Period{Type: "cpu", Unit: "nanoseconds", Value: 1e9 / 100},
	}},
	AppendValues: samples.AppendFirstContextValue,
}

var profileTypeOffCPU = &samples.TypeMetadata{
	SampleTypes:  []samples.SampleType{{Type: "off_cpu", Unit: "nanoseconds"}},
	ReportValues: true,
	AppendValues: samples.AppendFirstContextValue,
}

var profileTypeProbe = &samples.TypeMetadata{
	SampleTypes:  []samples.SampleType{{Type: "events", Unit: "count"}},
	AppendValues: samples.AppendFirstContextValue,
}

func singleFrameTrace(ty libpf.FrameType, mappingFile libpf.FrameMappingFile, lineno libpf.AddressOrLineno, funcName, sourceFile string, sourceLine libpf.SourceLineno) libpf.Frames {
	frames := make(libpf.Frames, 0, 1)
	var mapping libpf.FrameMapping
	if mappingFile != (libpf.FrameMappingFile{}) {
		mapping = libpf.NewFrameMapping(libpf.FrameMappingData{
			File: mappingFile,
		})
	}
	frames.Append(&libpf.Frame{
		Type:            ty,
		AddressOrLineno: lineno,
		FunctionName:    libpf.Intern(funcName),
		SourceFile:      libpf.Intern(sourceFile),
		SourceLine:      sourceLine,
		Mapping:         mapping,
	})
	return frames
}

func newReporter() *PPROFReporter {
	return newReporterWithTargets([]discovery.DiscoveredTarget{
		{
			"__process_pid__": "123",
			"service_name":    "service_a",
		},
	})
}

func newReporterWithTargets(targets []discovery.DiscoveredTarget) *PPROFReporter {
	tp := discovery.NewTargetProducer(discovery.TargetsOptions{
		Targets: targets,
	})
	return NewPPROF(
		slog.New(slog.DiscardHandler),
		&Config{
			SamplesPerSecond: 97,
			KernelFrames:     true,
		},
		tp,
		nil,
		func(context.Context, []PPROF) {},
	)
}

func TestPPROFReporter_DoesNotOverrideScopeLabels(t *testing.T) {
	rep := newReporterWithTargets([]discovery.DiscoveredTarget{
		{
			"__process_pid__":               "123",
			"service_name":                  "service_a",
			pyroscope.LabelOtelScopeName:    "user-scope",
			pyroscope.LabelOtelScopeVersion: "user-version",
		},
	})

	events := samples.SampleToEvents{
		{}: &samples.TraceEvents{
			Frames: singleFrameTrace(libpf.PythonFrame, libpf.FrameMappingFile{}, 0x30,
				"myfunc", "/bin/bar", 1234),
			Timestamps: []uint64{42},
		},
	}

	profiles := rep.createProfile(
		samples.ResourceKey{PID: 123},
		profileTypeSampling,
		events,
	)
	require.Len(t, profiles, 1)
	assert.Equal(t, "user-scope", profiles[0].Labels.Get(pyroscope.LabelOtelScopeName))
	assert.Equal(t, "user-version", profiles[0].Labels.Get(pyroscope.LabelOtelScopeVersion))
}

func TestPPROFReporter_StringAndFunctionTablePopulation(t *testing.T) {
	rep := newReporter()

	funcName := "myfunc"
	filePath := "/bin/bar"
	mappingFile := libpf.NewFrameMappingFile(libpf.FrameMappingFileData{
		FileID:   libpf.NewFileID(7, 8),
		FileName: libpf.Intern(filePath),
	})

	events := samples.SampleToEvents{
		{}: &samples.TraceEvents{
			Frames: singleFrameTrace(libpf.PythonFrame, mappingFile, 0x30,
				funcName, filePath, 1234),
			Timestamps: []uint64{42},
		},
	}

	profiles := rep.createProfile(
		samples.ResourceKey{PID: 123},
		profileTypeSampling,
		events,
	)
	require.Len(t, profiles, 1)
	assert.Equal(t, 1, profiles[0].Samples)
	assert.Equal(t, "service_a", profiles[0].Labels.Get("service_name"))
	assert.Equal(t, pyroscope.ScopeNameEBPF, profiles[0].Labels.Get(pyroscope.LabelOtelScopeName))

	p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
	require.NoError(t, err)

	p.TimeNanos = 0
	expected := `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 
Locations
     1: 0x30 M=1 myfunc /bin/bar:1234:0 s=0()
Mappings
1: 0x0/0x0/0x0 /bin/bar  [FN][LN]
`
	assert.Equal(t, expected, p.String())
}

func singleFrameNative(mappingFile libpf.FrameMappingFile, lineno libpf.AddressOrLineno, mappingStart, mappingEnd libpf.Address, mappingFileOffset uint64) libpf.Frames {
	frames := make(libpf.Frames, 0, 2)
	frames.Append(&libpf.Frame{
		Type:            libpf.NativeFrame,
		AddressOrLineno: lineno,
		Mapping: libpf.NewFrameMapping(libpf.FrameMappingData{
			File:       mappingFile,
			Start:      mappingStart,
			End:        mappingEnd,
			FileOffset: mappingFileOffset,
		}),
	})
	return frames
}

func TestPPROFReporter_NativeFrame(t *testing.T) {
	rep := newReporter()

	filePath := "/usr/lib/libexample.so"
	mappingFile := libpf.NewFrameMappingFile(libpf.FrameMappingFileData{
		FileID:   libpf.NewFileID(9, 10),
		FileName: libpf.Intern(filePath),
	})

	events := samples.SampleToEvents{
		{}: &samples.TraceEvents{
			Frames:     singleFrameNative(mappingFile, 0x1000, 0x1000, 0x2000, 0x100),
			Timestamps: []uint64{789},
		},
	}
	profiles := rep.createProfile(
		samples.ResourceKey{PID: 123},
		profileTypeSampling,
		events,
	)
	require.Len(t, profiles, 1)
	assert.Equal(t, "service_a", profiles[0].Labels.Get("service_name"))
	p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
	require.NoError(t, err)

	p.TimeNanos = 0
	expected := `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 
Locations
     1: 0x1000 M=1 
Mappings
1: 0x1000/0x2000/0x100 /usr/lib/libexample.so  
`
	assert.Equal(t, expected, p.String())
}

func TestPPROFReporter_WithoutMapping(t *testing.T) {
	rep := newReporter()

	frames := make(libpf.Frames, 0, 1)
	frames.Append(&libpf.Frame{
		Type:            libpf.KernelFrame,
		AddressOrLineno: 0x2000,
	})

	events := samples.SampleToEvents{
		{}: &samples.TraceEvents{
			Frames:     frames,
			Timestamps: []uint64{42},
		},
	}

	profiles := rep.createProfile(
		samples.ResourceKey{PID: 123},
		profileTypeSampling,
		events,
	)
	require.Len(t, profiles, 1)
	assert.Equal(t, "service_a", profiles[0].Labels.Get("service_name"))

	p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
	require.NoError(t, err)

	p.TimeNanos = 0
	expected := `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 
Locations
     1: 0x2000 M=1 
Mappings
1: 0x0/0x0/0x0   
`
	assert.Equal(t, expected, p.String())
}

func TestPPROFReporter_SpanAndTraceIDsBecomeSampleLabels(t *testing.T) {
	rep := newReporter()

	frames := make(libpf.Frames, 0, 1)
	frames.Append(&libpf.Frame{
		Type:            libpf.KernelFrame,
		AddressOrLineno: 0x2000,
	})

	spanIDOne := libpf.SpanID{1, 2, 3, 4, 5, 6, 7, 8}
	traceIDOne := libpf.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	spanIDTwo := libpf.SpanID{8, 7, 6, 5, 4, 3, 2, 1}
	traceIDTwo := libpf.TraceID{16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}

	events := samples.SampleToEvents{
		{Hash: libpf.NewTraceHash(0, 1), SpanID: spanIDOne, TraceID: traceIDOne}: {
			Frames:     frames,
			Timestamps: []uint64{42},
		},
		{Hash: libpf.NewTraceHash(0, 1), SpanID: spanIDTwo, TraceID: traceIDTwo}: {
			Frames:     frames,
			Timestamps: []uint64{43},
		},
	}

	profiles := rep.createProfile(
		samples.ResourceKey{PID: 123},
		profileTypeSampling,
		events,
	)
	require.Len(t, profiles, 1)
	assert.Equal(t, "service_a", profiles[0].Labels.Get("service_name"))

	p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
	require.NoError(t, err)
	require.Len(t, p.Sample, 2)

	got := map[string]string{}
	for _, sample := range p.Sample {
		require.Contains(t, sample.Label, "span_id")
		require.Contains(t, sample.Label, "trace_id")
		require.Len(t, sample.Label["span_id"], 1)
		require.Len(t, sample.Label["trace_id"], 1)
		got[sample.Label["span_id"][0]] = sample.Label["trace_id"][0]
	}

	assert.Equal(t, map[string]string{
		hex.EncodeToString(spanIDOne[:]): hex.EncodeToString(traceIDOne[:]),
		hex.EncodeToString(spanIDTwo[:]): hex.EncodeToString(traceIDTwo[:]),
	}, got)
}

func TestPPROFReporter_CustomLabelsBecomeSampleLabels(t *testing.T) {
	spanID := libpf.SpanID{1, 2, 3, 4, 5, 6, 7, 8}

	for _, tc := range []struct {
		name     string
		key      samples.SampleKey
		labels   map[libpf.String]libpf.String
		expected map[string][]string
	}{
		{
			name: "custom labels",
			labels: map[libpf.String]libpf.String{
				libpf.Intern("endpoint"): libpf.Intern("/checkout"),
				libpf.Intern("tenant"):   libpf.Intern("239"),
			},
			expected: map[string][]string{
				"endpoint": {"/checkout"},
				"tenant":   {"239"},
			},
		},
		{
			name: "span id of the sample overrides custom label",
			key:  samples.SampleKey{SpanID: spanID},
			labels: map[libpf.String]libpf.String{
				libpf.Intern("span_id"):  libpf.Intern("custom"),
				libpf.Intern("endpoint"): libpf.Intern("/checkout"),
			},
			expected: map[string][]string{
				"span_id":  {hex.EncodeToString(spanID[:])},
				"endpoint": {"/checkout"},
			},
		},
		{
			name: "no labels",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep := newReporter()
			profiles := rep.createProfile(
				samples.ResourceKey{PID: 123},
				profileTypeSampling,
				samples.SampleToEvents{
					tc.key: {
						Frames: singleFrameTrace(libpf.PythonFrame, libpf.FrameMappingFile{}, 0x30,
							"myfunc", "/bin/bar", 1234),
						Timestamps: []uint64{42},
						Labels:     tc.labels,
					},
				},
			)
			require.Len(t, profiles, 1)

			p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
			require.NoError(t, err)
			require.Len(t, p.Sample, 1)
			assert.Equal(t, tc.expected, p.Sample[0].Label)
		})
	}
}

func TestPPROFReporter_UsesProfileType(t *testing.T) {
	for _, tc := range []struct {
		name        string
		profileType *samples.TypeMetadata
		values      []int64
		sampleType  string
		sampleUnit  string
		value       int64
	}{
		{
			name:        "sampling",
			profileType: profileTypeSampling,
			sampleType:  "cpu",
			sampleUnit:  "nanoseconds",
			value:       2 * (time.Second.Nanoseconds() / 97),
		},
		{
			name:        "off CPU",
			profileType: profileTypeOffCPU,
			values:      []int64{10, 20},
			sampleType:  "offcpu",
			sampleUnit:  "nanoseconds",
			value:       30,
		},
		{
			name:        "probe",
			profileType: profileTypeProbe,
			sampleType:  "uprobe",
			sampleUnit:  "count",
			value:       2,
		},
		{
			name: "unknown",
			profileType: &samples.TypeMetadata{
				SampleTypes: []samples.SampleType{{Type: "unknown"}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep := newReporter()
			profiles := rep.createProfile(samples.ResourceKey{PID: 123}, tc.profileType, samples.SampleToEvents{
				{}: {
					Frames:     singleFrameTrace(libpf.KernelFrame, libpf.FrameMappingFile{}, 0x2000, "", "", 0),
					Timestamps: []uint64{42, 43},
					Values:     tc.values,
				},
			})

			if tc.name == "unknown" {
				assert.Empty(t, profiles)
				return
			}

			require.Len(t, profiles, 1)
			p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
			require.NoError(t, err)
			require.Len(t, p.SampleType, 1)
			require.Len(t, p.Sample, 1)
			assert.Equal(t, tc.sampleType, p.SampleType[0].Type)
			assert.Equal(t, tc.sampleUnit, p.SampleType[0].Unit)
			assert.Equal(t, tc.value, p.Sample[0].Value[0])
		})
	}
}

func TestPPROFReporter_Bug(t *testing.T) {
	rep := newReporter()

	frames := make(libpf.Frames, 0, 1)
	frames.Append(&libpf.Frame{
		Type:            libpf.KernelFrame,
		AddressOrLineno: 0x2000,
	})
	frames.Append(&libpf.Frame{
		Type:         libpf.PythonFrame,
		FunctionName: libpf.Intern("f1"),
		SourceLine:   42,
	})
	frames.Append(&libpf.Frame{
		Type:         libpf.PythonFrame,
		FunctionName: libpf.Intern("f2"),
		SourceLine:   239,
	})
	frames.Append(&libpf.Frame{
		Type:         libpf.PythonFrame,
		FunctionName: libpf.Intern("f2"),
		SourceLine:   240,
	})

	events := samples.SampleToEvents{
		{}: &samples.TraceEvents{
			Frames:     frames,
			Timestamps: []uint64{42},
		},
	}

	profiles := rep.createProfile(
		samples.ResourceKey{PID: 123},
		profileTypeSampling,
		events,
	)
	require.Len(t, profiles, 1)
	assert.Equal(t, "service_a", profiles[0].Labels.Get("service_name"))

	p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
	require.NoError(t, err)

	p.TimeNanos = 0
	expected := `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 3 4 
Locations
     1: 0x2000 M=1 
     2: 0x0 M=2 f1 :42:0 s=0()
     3: 0x0 M=2 f2 :239:0 s=0()
     4: 0x0 M=2 f2 :240:0 s=0()
Mappings
1: 0x0/0x0/0x0   
2: 0x0/0x0/0x0   [FN][LN]
`
	assert.Equal(t, expected, p.String())
}

func TestPPROFReporter_SymbolizationFlags(t *testing.T) {
	mapping := func(name string, id uint64) libpf.FrameMapping {
		return libpf.NewFrameMapping(libpf.FrameMappingData{
			File: libpf.NewFrameMappingFile(libpf.FrameMappingFileData{
				FileID:   libpf.NewFileID(id, id),
				FileName: libpf.Intern(name),
			}),
			Start: libpf.Address(id << 20),
			End:   libpf.Address(id<<20 + 0x10000),
		})
	}
	libc := mapping("libc.so.6", 1)
	exe := mapping("work_c", 2)
	native := func(m libpf.FrameMapping, addr libpf.AddressOrLineno, name string) *libpf.Frame {
		return &libpf.Frame{Type: libpf.NativeFrame, AddressOrLineno: addr, FunctionName: libpf.Intern(name), Mapping: m}
	}
	kernel := func(addr libpf.AddressOrLineno, name string) *libpf.Frame {
		return &libpf.Frame{Type: libpf.KernelFrame, AddressOrLineno: addr, FunctionName: libpf.Intern(name)}
	}
	python := func(name string, line libpf.SourceLineno) *libpf.Frame {
		return &libpf.Frame{Type: libpf.PythonFrame, FunctionName: libpf.Intern(name), SourceFile: libpf.Intern("work.py"), SourceLine: line}
	}

	tests := []struct {
		name           string
		commMode       args.CommMode
		stubs          bool
		noKernelFrames bool
		frames         []*libpf.Frame
		expected       string
	}{
		{
			name: "partially symbolized native mapping",
			frames: []*libpf.Frame{
				native(exe, 0x2000, "main"),
				native(libc, 0x1100, ""),
				native(libc, 0x1200, "__libc_start_main"),
				native(exe, 0x2100, "_start"),
			},
			expected: `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 3 4 
Locations
     1: 0x2000 M=1 main :0:0 s=0()
     2: 0x1100 M=2 
     3: 0x1200 M=2 __libc_start_main :0:0 s=0()
     4: 0x2100 M=1 _start :0:0 s=0()
Mappings
1: 0x200000/0x210000/0x0 work_c  [FN]
2: 0x100000/0x110000/0x0 libc.so.6  
`,
		},
		{
			name: "unsymbolized kernel frame does not affect python frames",
			frames: []*libpf.Frame{
				kernel(0xffff0000, ""),
				python("leaf_py", 3),
				python("main_py", 1),
			},
			expected: `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 3 
Locations
     1: 0xffff0000 M=1 
     2: 0x0 M=2 leaf_py work.py:3:0 s=0()
     3: 0x0 M=2 main_py work.py:1:0 s=0()
Mappings
1: 0x0/0x0/0x0   
2: 0x0/0x0/0x0   [FN][LN]
`,
		},
		{
			name: "python frame without line number",
			frames: []*libpf.Frame{
				python("leaf_py", 3),
				python("main_py", 0),
			},
			expected: `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 
Locations
     1: 0x0 M=1 leaf_py work.py:3:0 s=0()
     2: 0x0 M=1 main_py work.py:0:0 s=0()
Mappings
1: 0x0/0x0/0x0   [FN]
`,
		},
		{
			name: "native frame without mapping does not affect kernel frames",
			frames: []*libpf.Frame{
				kernel(0xffff0000, "do_syscall_64"),
				{Type: libpf.NativeFrame, AddressOrLineno: 0xface000},
			},
			expected: `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 
Locations
     1: 0xffff0000 M=1 do_syscall_64 :0:0 s=0()
     2: 0xface000 M=2 
Mappings
1: 0x0/0x0/0x0   [FN]
2: 0x0/0x0/0x0   
`,
		},
		{
			name:     "comm stackframe next to unsymbolized kernel frame",
			commMode: args.CommModeStackframe,
			frames: []*libpf.Frame{
				kernel(0xffff0000, ""),
			},
			expected: `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 
Locations
     1: 0xffff0000 M=1 
     2: 0x0 M=2 worker :0:0 s=0()
Mappings
1: 0x0/0x0/0x0   
2: 0x0/0x0/0x0   [FN]
`,
		},
		{
			name:  "unsymbolized stubs keep partially symbolized native mapping symbolized",
			stubs: true,
			frames: []*libpf.Frame{
				native(libc, 0x1100, ""),
				native(libc, 0x1200, "__libc_start_main"),
			},
			expected: `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 
Locations
     1: 0x1100 M=1 $ libc.so.6 + 0x1100 :0:0 s=0()
     2: 0x1200 M=1 __libc_start_main :0:0 s=0()
Mappings
1: 0x100000/0x110000/0x0 libc.so.6  [FN]
`,
		},
		{
			name:           "disabled kernel frames do not create a fake mapping",
			noKernelFrames: true,
			frames: []*libpf.Frame{
				kernel(0xffff0000, ""),
				python("leaf_py", 3),
			},
			expected: `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 
Locations
     1: 0x0 M=1 leaf_py work.py:3:0 s=0()
Mappings
1: 0x0/0x0/0x0   [FN][LN]
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := newReporter()
			rep.cfg.CommMode = tt.commMode
			rep.cfg.ReporterUnsymbolizedStubs = tt.stubs
			rep.cfg.KernelFrames = !tt.noKernelFrames
			frames := make(libpf.Frames, 0, len(tt.frames))
			for _, f := range tt.frames {
				frames.Append(f)
			}
			events := samples.SampleToEvents{
				{Comm: libpf.NewCommFromString("worker")}: &samples.TraceEvents{
					Frames:     frames,
					Timestamps: []uint64{42},
				},
			}
			profiles := rep.createProfile(samples.ResourceKey{PID: 123}, profileTypeSampling, events)
			require.Len(t, profiles, 1)
			p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
			require.NoError(t, err)

			p.TimeNanos = 0
			assert.Equal(t, tt.expected, p.String())
		})
	}
}

func TestPPROFReporter_Demangle(t *testing.T) {
	fid := libpf.NewFileID(7, 13)
	key := symbolizerKey{
		fid:  fid,
		addr: 0xcafe00de,
	}
	rep := newReporter()
	rep.symbols = &symbolizer{
		symbols: map[symbolizerKey]irsymcache.SourceInfo{
			key: {
				LineNumber:   9,
				FunctionName: libpf.Intern("_ZN15PlatformMonitor4waitEm"),
			},
		},
	}
	rep.cfg.Demangle = "full"

	frames := make(libpf.Frames, 0, 1)
	frames.Append(&libpf.Frame{
		Type:            libpf.KernelFrame,
		AddressOrLineno: 0x2000,
	})
	frames.Append(&libpf.Frame{ // a native frame without a valid mapping should not be symbolized
		Type:            libpf.NativeFrame,
		AddressOrLineno: 0xface000,
	})
	frames.Append(&libpf.Frame{ // a native frame with a mapping, already symbolized, should not be symbolized again
		Type:            libpf.NativeFrame,
		FunctionName:    libpf.Intern("_ZN18ConcurrentGCThread3runEv"),
		AddressOrLineno: 0xcafe00ef,
		Mapping: libpf.NewFrameMapping(libpf.FrameMappingData{
			File: libpf.NewFrameMappingFile(libpf.FrameMappingFileData{
				FileID:   fid,
				FileName: libpf.Intern("libfoo.so"),
			}),
			Start: 0xcafe0000,
			End:   0xcafe1000,
		}),
	})
	frames.Append(&libpf.Frame{ // a native frame with a mapping should be symbolized
		Type:            libpf.NativeFrame,
		FunctionName:    libpf.NullString,
		AddressOrLineno: 0xcafe00de,
		Mapping: libpf.NewFrameMapping(libpf.FrameMappingData{
			File: libpf.NewFrameMappingFile(libpf.FrameMappingFileData{
				FileID:   fid,
				FileName: libpf.Intern("libfoo.so"),
			}),
			Start: 0xcafe0000,
			End:   0xcafe1000,
		}),
	})

	events := samples.SampleToEvents{
		{}: &samples.TraceEvents{
			Frames:     frames,
			Timestamps: []uint64{42},
		},
	}

	profiles := rep.createProfile(
		samples.ResourceKey{PID: 123},
		profileTypeSampling,
		events,
	)
	require.Len(t, profiles, 1)
	assert.Equal(t, "service_a", profiles[0].Labels.Get("service_name"))

	p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
	require.NoError(t, err)

	p.TimeNanos = 0
	expected := `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 3 4 
Locations
     1: 0x2000 M=1 
     2: 0xface000 M=2 
     3: 0xcafe00ef M=3 ConcurrentGCThread::run() :0:0 s=0()
     4: 0xcafe00de M=3 PlatformMonitor::wait(unsigned long) :0:0 s=0()
Mappings
1: 0x0/0x0/0x0   
2: 0x0/0x0/0x0   
3: 0xcafe0000/0xcafe1000/0x0 libfoo.so  [FN]
`
	assert.Equal(t, expected, p.String())
}

func TestPPROFReporter_UnsymbolizedStub(t *testing.T) {
	rep := newReporter()
	rep.symbols = &symbolizer{}
	rep.cfg.ReporterUnsymbolizedStubs = true

	frames := make(libpf.Frames, 0, 1)
	frames.Append(&libpf.Frame{
		Type:            libpf.KernelFrame,
		AddressOrLineno: 0x2000,
	})
	frames.Append(&libpf.Frame{
		Type:            libpf.NativeFrame,
		AddressOrLineno: 0xface000,
	})
	frames.Append(&libpf.Frame{
		Type:            libpf.NativeFrame,
		AddressOrLineno: 0xcafe00ef,
		Mapping: libpf.NewFrameMapping(libpf.FrameMappingData{
			File: libpf.NewFrameMappingFile(libpf.FrameMappingFileData{
				FileID:   libpf.NewFileID(7, 13),
				FileName: libpf.Intern("libfoo.so"),
			}),
			Start: 0xcafe0000,
			End:   0xcafe1000,
		}),
	})

	events := samples.SampleToEvents{
		{}: &samples.TraceEvents{
			Frames:     frames,
			Timestamps: []uint64{42},
		},
	}

	profiles := rep.createProfile(
		samples.ResourceKey{PID: 123},
		profileTypeSampling,
		events,
	)
	require.Len(t, profiles, 1)
	assert.Equal(t, "service_a", profiles[0].Labels.Get("service_name"))

	p, err := profile.Parse(bytes.NewReader(profiles[0].Raw))
	require.NoError(t, err)

	p.TimeNanos = 0
	expected := `PeriodType: cpu nanoseconds
Period: 10309278
Samples:
cpu/nanoseconds
   10309278: 1 2 3 
Locations
     1: 0x2000 M=1 
     2: 0xface000 M=2 
     3: 0xcafe00ef M=3 $ libfoo.so + 0xcafe00ef :0:0 s=0()
Mappings
1: 0x0/0x0/0x0   
2: 0x0/0x0/0x0   
3: 0xcafe0000/0xcafe1000/0x0 libfoo.so  [FN]
`
	assert.Equal(t, expected, p.String())
}

type symbolizer struct {
	symbols map[symbolizerKey]irsymcache.SourceInfo
}

type symbolizerKey struct {
	fid  libpf.FileID
	addr uint64
}

func (s symbolizer) ExecutableKnown(id libpf.FileID) bool {
	return true
}

func (s symbolizer) ObserveExecutable(id libpf.FileID, ref *pfelf.Reference) error {
	return nil
}

func (s symbolizer) ResolveAddress(file libpf.FileID, addr uint64) (irsymcache.SourceInfo, error) {
	return s.symbols[symbolizerKey{fid: file, addr: addr}], nil
}

func (s symbolizer) Cleanup() {

}

func TestPPROFReporter_ReportingIntervalJitter(t *testing.T) {
	const (
		reportInterval = 30 * time.Millisecond
		reportCount    = 15
	)

	t.Run("zero jitter keeps the interval fixed", func(t *testing.T) {
		// The reporting loop relies on AddJitter returning the base interval
		// when the jitter is zero; that is what keeps the behavior unchanged
		// for configurations that don't set reporter_jitter.
		assert.Equal(t, reportInterval, libpf.AddJitter(reportInterval, 0))
	})

	t.Run("jitter varies the reporting interval", func(t *testing.T) {
		mut := sync.Mutex{}
		var reportTimes []time.Time
		rep := NewPPROF(
			slog.New(slog.DiscardHandler),
			&Config{
				ReportInterval: reportInterval,
				ReportJitter:   0.9,
			},
			discovery.NewTargetProducer(discovery.TargetsOptions{}),
			nil,
			func(context.Context, []PPROF) {
				mut.Lock()
				reportTimes = append(reportTimes, time.Now())
				mut.Unlock()
			},
		)

		require.NoError(t, rep.Start(context.Background()))
		require.Eventually(t, func() bool {
			mut.Lock()
			defer mut.Unlock()
			return len(reportTimes) >= reportCount
		}, 10*time.Second, 5*time.Millisecond)
		rep.Stop()

		mut.Lock()
		defer mut.Unlock()
		require.GreaterOrEqual(t, len(reportTimes), 2)

		intervals := make([]time.Duration, 0, len(reportTimes)-1)
		for i := 1; i < len(reportTimes); i++ {
			intervals = append(intervals, reportTimes[i].Sub(reportTimes[i-1]))
		}

		// With jitter 0.9 the effective interval is drawn from
		// [0.1*interval, 1.9*interval]. If the jitter is not applied, every
		// interval is exactly the fixed interval.
		varies := false
		for _, d := range intervals {
			if diff := d - reportInterval; diff > 2*time.Millisecond || diff < -2*time.Millisecond {
				varies = true
				break
			}
		}
		assert.True(t, varies, "expected at least one reporting interval to differ from the fixed interval")
	})
}
