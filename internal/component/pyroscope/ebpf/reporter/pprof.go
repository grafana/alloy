//go:build unix

package reporter

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/google/pprof/profile"
	"github.com/grafana/alloy/internal/component/pyroscope"
	"github.com/grafana/alloy/internal/component/pyroscope/ebpf/discovery"
	"github.com/grafana/alloy/internal/component/pyroscope/ebpf/reporter/args"
	"github.com/grafana/alloy/internal/component/pyroscope/ebpf/symb/irsymcache"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"go.opentelemetry.io/ebpf-profiler/libpf"
	"go.opentelemetry.io/ebpf-profiler/libpf/xsync"
	"go.opentelemetry.io/ebpf-profiler/process"
	"go.opentelemetry.io/ebpf-profiler/reporter/samples"
)

var vdsoPathName = libpf.Intern(process.VdsoPathName)

type PPROF struct {
	Raw     []byte
	Samples int
	Labels  labels.Labels
}

type PPROFConsumer func(ctx context.Context, p []PPROF)

type Config struct {
	ReportInterval            time.Duration
	SamplesPerSecond          int64
	Demangle                  string
	ReporterUnsymbolizedStubs bool
	PIDLabel                  bool
	CommMode                  args.CommMode
	KernelFrames              bool
}
type PPROFReporter struct {
	cfg *Config
	log *slog.Logger

	consumer PPROFConsumer
	symbols  irsymcache.NativeSymbolResolver

	traceEvents xsync.RWMutex[samples.TraceEventsTree]
	// Protected by traceEvents; marks the start of the current collection window.
	// Set by Start, not NewPPROF: waiting for targets and loading eBPF programs
	// can delay profiling long after construction.
	intervalStart time.Time

	sd discovery.TargetProducer

	wg              sync.WaitGroup
	cancelReporting context.CancelFunc
}

func NewPPROF(log *slog.Logger,
	cfg *Config,
	sd discovery.TargetProducer,
	symbols irsymcache.NativeSymbolResolver,
	consumer PPROFConsumer,
) *PPROFReporter {

	tree := make(samples.TraceEventsTree)
	return &PPROFReporter{
		cfg:         cfg,
		log:         log,
		traceEvents: xsync.NewRWMutex(tree),
		sd:          sd,
		consumer:    consumer,
		symbols:     symbols,
	}
}

func (p *PPROFReporter) ReportTraceEvent(trace *libpf.Trace, meta *samples.TraceEventMeta) error {
	if meta.ProfileType == nil {
		return fmt.Errorf("skip reporting trace: profile type is nil")
	}

	key := samples.ResourceKey{
		ContainerID:    meta.ContainerID,
		PID:            int64(meta.PID),
		ExecutablePath: meta.ExecutablePath,
	}

	eventsTree := p.traceEvents.WLock()
	defer p.traceEvents.WUnlock(&eventsTree)

	if _, exists := (*eventsTree)[key]; !exists {
		(*eventsTree)[key] = samples.ResourceToProfiles{
			EnvVars: meta.EnvVars,
			Events:  make(map[*samples.TypeMetadata]samples.SampleToEvents),
		}
	}

	rtp := (*eventsTree)[key]
	if _, exists := rtp.Events[meta.ProfileType]; !exists {
		rtp.Events[meta.ProfileType] = make(samples.SampleToEvents)
	}

	sampleKey := samples.SampleKey{
		Hash:    trace.Hash(),
		Comm:    meta.Comm,
		TID:     int64(meta.TID),
		CPU:     int64(meta.CPU),
		SpanID:  meta.SpanID,
		TraceID: meta.TraceID,
	}
	if events, exists := rtp.Events[meta.ProfileType][sampleKey]; exists {
		events.Timestamps = append(events.Timestamps, uint64(meta.Timestamp))
		events.Values = meta.ProfileType.AppendValues(events.Values, meta)
		return nil
	}

	rtp.Events[meta.ProfileType][sampleKey] = &samples.TraceEvents{
		Frames:     trace.Frames,
		Timestamps: []uint64{uint64(meta.Timestamp)},
		Values:     meta.ProfileType.AppendValues(nil, meta),
		Labels:     trace.CustomLabels,
	}
	return nil
}

// SetSnapshotSource is a no-op: probe snapshots (e.g. live heap) are not exported by this reporter.
func (p *PPROFReporter) SetSnapshotSource(samples.SnapshotSource) {}

func (p *PPROFReporter) Start(ctx context.Context) error {
	ctx, cancelReporting := context.WithCancel(ctx)
	p.cancelReporting = cancelReporting

	traceEventsPtr := p.traceEvents.WLock()
	p.intervalStart = time.Now()
	p.traceEvents.WUnlock(&traceEventsPtr)

	p.wg.Add(1)

	go func() {
		defer p.wg.Done()
		tick := time.NewTicker(p.cfg.ReportInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				p.reportProfile(ctx)
			}
		}
	}()

	return nil
}

func (p *PPROFReporter) Stop() {
	if p.cancelReporting != nil {
		p.cancelReporting()
	}
	p.wg.Wait()
}

func (p *PPROFReporter) reportProfile(ctx context.Context) {
	traceEventsPtr := p.traceEvents.WLock()
	intervalEnd := time.Now()
	intervalStart := p.intervalStart
	p.intervalStart = intervalEnd
	reportedEvents := *traceEventsPtr
	newEvents := make(samples.TraceEventsTree)
	*traceEventsPtr = newEvents
	p.traceEvents.WUnlock(&traceEventsPtr)
	var profiles []PPROF
	for resourceKey, rtp := range reportedEvents {
		for profileType, events := range rtp.Events {
			pp := p.createProfile(intervalStart, intervalEnd, resourceKey, profileType, events)
			profiles = append(profiles, pp...)
		}
	}

	p.consumer(ctx, profiles)
	sz := 0
	for _, it := range profiles {
		sz += len(it.Raw)
	}
	p.log.Debug("pprof report successful", "count", len(profiles), "total-size", sz)
}

func (p *PPROFReporter) createProfile(intervalStart, intervalEnd time.Time, resourceKey samples.ResourceKey, profileType *samples.TypeMetadata, events map[samples.SampleKey]*samples.TraceEvents) []PPROF {
	defer func() {
		if p.symbols != nil {
			p.symbols.Cleanup()
		}
	}()

	bs := NewProfileBuilders(BuildersOptions{
		SampleRate:    p.cfg.SamplesPerSecond,
		PerPIDProfile: true,
		ProfileType:   profileType,
		TimeNanos:     intervalStart.UnixNano(),
		DurationNanos: intervalEnd.Sub(intervalStart).Nanoseconds(),
	})

	for sampleKey, traceInfo := range events {
		target := p.sd.FindTarget(uint32(resourceKey.PID), resourceKey.ContainerID.String())
		if target == nil {
			continue
		}
		b, err := bs.BuilderForSample(target, uint32(resourceKey.PID))
		if err != nil {
			p.log.Error("failed to create profile builder", "err", err)
			return nil
		}

		s := b.NewSample(len(traceInfo.Frames))
		comm := sampleKey.Comm.String()
		sampleLabels := make(map[string][]string, len(traceInfo.Labels))
		for k, v := range traceInfo.Labels {
			sampleLabels[k.String()] = []string{v.String()}
		}
		if comm != "" && p.cfg.CommMode.Label() {
			sampleLabels["comm"] = []string{comm}
		}
		if p.cfg.PIDLabel {
			sampleLabels["pid"] = []string{strconv.FormatInt(resourceKey.PID, 10)}
		}
		if sampleKey.SpanID != libpf.InvalidSpanID {
			sampleLabels["span_id"] = []string{hex.EncodeToString(sampleKey.SpanID[:])}
		}
		if sampleKey.TraceID != libpf.InvalidTraceID {
			sampleLabels["trace_id"] = []string{hex.EncodeToString(sampleKey.TraceID[:])}
		}
		if len(sampleLabels) > 0 {
			s.Label = sampleLabels
		}

		if profileType.ReportValues {
			sum := int64(0)
			for _, t := range traceInfo.Values {
				sum += t
			}
			b.AddValue(sum, s)
		} else {
			b.AddValue(int64(len(traceInfo.Timestamps)), s)
		}

		for i := range traceInfo.Frames {
			fr := traceInfo.Frames[i].Value()
			if !p.cfg.KernelFrames && fr.Type == libpf.KernelFrame {
				continue
			}
			var (
				mapping  *profile.Mapping
				location *profile.Location
				fresh    bool
			)
			if fr.Mapping.Valid() {
				mappingData := fr.Mapping.Value()
				pfMapping := mappingData.File.Value()
				mapping, fresh = b.Mapping(mappingData.Start, mappingData.File)
				if fresh {
					mapping.Start = uint64(mappingData.Start)
					mapping.Limit = uint64(mappingData.End)
					mapping.Offset = mappingData.FileOffset
					mapping.File = pfMapping.FileName.String()
					mapping.BuildID = pfMapping.GnuBuildID
				}
			} else {
				mapping = b.FakeMapping(fr.Type)
			}

			location, fresh = b.Location(mapping, fr.AddressOrLineno, fr.FunctionName, fr.SourceLine)
			if fresh {
				location.Mapping = mapping
				location.Address = uint64(fr.AddressOrLineno)
				switch fr.Type {
				case libpf.NativeFrame:
					p.symbolizeNativeFrame(b, location, fr)
					if fr.FunctionName == libpf.NullString {
						if location.Line == nil && p.cfg.ReporterUnsymbolizedStubs {
							p.symbolizeStub(b, location, fr)
						}
					} else {
						location.Line = []profile.Line{{
							Function: b.Function(
								p.demangle(fr.FunctionName),
								fr.SourceFile,
							),
						}}
					}

				default:
					if fr.Type.IsAbort() {
						// Be explicit about unknown frames so that we do introduce unknown unknowns.
						location.Line = []profile.Line{{
							Line: 0,
							Function: b.Function(
								libpf.Intern("[unknown]"),
								libpf.Intern("[unknown]"),
							)},
						}
					} else if fr.FunctionName != libpf.NullString {
						location.Line = []profile.Line{{
							Line: int64(fr.SourceLine),
							Function: b.Function(
								fr.FunctionName,
								fr.SourceFile,
							)},
						}
					}
				}
			}
			if fr.Type == libpf.PythonFrame && len(location.Line) == 1 && location.Line[0].Function.Name == "<interpreter trampoline>" {
				continue
			}
			s.Location = append(s.Location, location)
		}
		if comm != "" && p.cfg.CommMode.Stackframe() {
			s.Location = append(s.Location, b.CommLocation(comm))
		}
	}
	res := make([]PPROF, 0, len(bs.Builders))
	for _, b := range bs.Builders {
		buf := bytes.NewBuffer(nil)
		_, err := b.Write(buf)
		if err != nil {
			p.log.Error("failed to encode profile", "err", err)
			continue
		}
		_, ls := b.Target.Labels()
		metric := discovery.MetricValueProcessCPU
		if profileType.ReportValues {
			metric = discovery.MetricValueOffCPU
		}

		builder := labels.NewBuilder(ls)
		builder.Set(model.MetricNameLabel, metric)
		pyroscope.AddScopeLabels(builder, pyroscope.ScopeNameEBPF)
		res = append(res, PPROF{
			Raw:     buf.Bytes(),
			Samples: len(b.Profile.Sample),
			Labels:  builder.Labels(),
		})
	}
	return res
}

func (p *PPROFReporter) symbolizeNativeFrame(
	b *ProfileBuilder,
	loc *profile.Location,
	fr libpf.Frame,
) {

	if !fr.Mapping.Valid() {
		return
	}
	mappingFile := fr.Mapping.Value().File.Value()
	if mappingFile.FileName == vdsoPathName {
		return
	}
	if p.symbols == nil {
		return
	}
	irsymcache.SymbolizeNativeFrame(p.symbols, mappingFile.FileName, fr.AddressOrLineno, mappingFile.FileID, func(si irsymcache.SourceInfo) {
		name := si.FunctionName
		if name == libpf.NullString && si.FilePath == libpf.NullString {
			return
		}
		name = p.demangle(name)
		line := profile.Line{Function: b.Function(name, si.FilePath)}
		loc.Line = append(loc.Line, line)
	})
}

func (p *PPROFReporter) symbolizeStub(b *ProfileBuilder, location *profile.Location, fr libpf.Frame) {
	if location.Mapping.File == "" {
		return
	}
	location.Line = []profile.Line{{
		Function: b.Function(
			libpf.Intern(fmt.Sprintf("$ %s + 0x%x", location.Mapping.File, fr.AddressOrLineno)),
			fr.SourceFile,
		),
	}}
}
