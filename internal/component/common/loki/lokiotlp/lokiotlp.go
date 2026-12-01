// Package lokiotlp converts Loki log entries to OpenTelemetry logs and back.
//
// It is shared by otelcol.receiver.loki, otelcol.exporter.loki, and the OTel
// Engine adapter for native Loki components. Each conversion is configured
// with options that each change one thing. The defaults are what the two
// components have always done.
//
// With [RoundTripLogs] and [RoundTripEntries], Loki data that goes to
// OpenTelemetry and back is unchanged. Labels then travel as resource attributes, listed in the
// "loki.resource.labels" hint, and structured metadata travels as record
// attributes. Attributes a processor adds come back as structured metadata.
//
// Known limits of that round trip: label names are normalized, so consecutive
// underscores collapse (a__b becomes a_b), the entry's created time and parsed
// fields are not carried, structured metadata names must be unique per entry,
// and severity, trace and span IDs, and scope data set by a processor are
// dropped.
package lokiotlp

import (
	"path"
	"slices"
	"strings"

	"github.com/grafana/loki/pkg/push"
	loki_translator "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/translator/loki"
	"github.com/prometheus/common/model"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"

	"github.com/grafana/alloy/internal/component/common/loki"
)

// Hints are attributes which tell the contrib Loki translator how to build
// Loki data. The translator defines them but doesn't export them.
const (
	// hintAttributeLabels lists the record attributes which are labels.
	hintAttributeLabels = "loki.attribute.labels"
	// hintResourceLabels lists the resource attributes which are labels.
	hintResourceLabels = "loki.resource.labels"
	// hintFormat sets how the line is encoded: json, logfmt or raw.
	hintFormat = "loki.format"
	// hintTenant names the attribute which holds the tenant.
	hintTenant = "loki.tenant"
)

// Default labels which the contrib Loki translator adds.
const (
	DefaultLabelExporter = "exporter" // exporter="OTLP"
	DefaultLabelJob      = "job"      // From service.namespace and service.name.
	DefaultLabelInstance = "instance" // From service.instance.id.
	DefaultLabelLevel    = "level"    // From the severity.
)

// RoundTripLogs and RoundTripEntries convert Loki data to OpenTelemetry logs
// and back without changing it. The OTel Engine adapter for native Loki
// components uses them.
var (
	RoundTripLogs    = LogsOptions{LabelsAsResourceAttributes: true, LogFileAttributes: false}
	RoundTripEntries = EntryOptions{DefaultLabelsEnabled: NoDefaultLabels(), StructuredMetadata: true}
)

// LogsOptions configures how Loki entries become OpenTelemetry logs.
type LogsOptions struct {
	// LabelsAsResourceAttributes puts each stream's labels in the attributes
	// of its own resource, listed in the "loki.resource.labels" hint. When
	// false, labels go in each record's attributes, listed in the
	// "loki.attribute.labels" hint, and all streams share one resource.
	LabelsAsResourceAttributes bool

	// LogFileAttributes adds the log.file.path and log.file.name attributes
	// to entries of streams that have a filename label.
	LogFileAttributes bool
}

// BatchToLogs converts a batch.
func (o LogsOptions) BatchToLogs(batch loki.Batch) plog.Logs {
	logs := plog.NewLogs()
	for _, stream := range batch.Streams() {
		o.appendStream(logs, stream.Labels, stream.Entries...)
	}
	return logs
}

// EntryToLogs converts one entry with labels lset.
func (o LogsOptions) EntryToLogs(lset model.LabelSet, entry push.Entry) plog.Logs {
	logs := plog.NewLogs()
	o.appendStream(logs, lset, entry)
	return logs
}

func (o LogsOptions) appendStream(logs plog.Logs, lset model.LabelSet, entries ...push.Entry) {
	names := sortedLabelNames(lset)
	hint := strings.Join(names, ",")

	var records plog.LogRecordSlice
	recordLabels := lset
	if o.LabelsAsResourceAttributes {
		rl := logs.ResourceLogs().AppendEmpty()
		res := rl.Resource().Attributes()
		res.EnsureCapacity(len(names) + 1)
		for _, name := range names {
			res.PutStr(name, string(lset[model.LabelName(name)]))
		}
		res.PutStr(hintResourceLabels, hint)
		records = rl.ScopeLogs().AppendEmpty().LogRecords()
		recordLabels = nil
	} else {
		if logs.ResourceLogs().Len() == 0 {
			logs.ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty()
		}
		records = logs.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords()
	}
	records.EnsureCapacity(records.Len() + len(entries))

	filename, hasFilename := lset["filename"]
	for _, entry := range entries {
		lr := records.AppendEmpty()

		if o.LogFileAttributes && hasFilename {
			filenameStr := string(filename)
			// The `lokireceiver` from the opentelemetry-collector-contrib
			// repo adds these two attributes based on these "semantic
			// conventions for log media".
			// https://opentelemetry.io/docs/reference/specification/logs/semantic_conventions/media/
			lr.Attributes().PutStr("log.file.path", filenameStr)
			lr.Attributes().PutStr("log.file.name", path.Base(filenameStr))
		}

		if len(recordLabels) > 0 {
			// It is used to detect which attributes should be promoted to labels
			// when transforming back from OTel -> Loki.
			lr.Attributes().PutStr(hintAttributeLabels, hint)
		}

		// Sets the timestamp, the observed timestamp, the line as the body,
		// and the labels and structured metadata as attributes.
		loki_translator.ConvertEntryToLogRecord(&entry, &lr, recordLabels, true)
	}
}

// EntryOptions configures how OpenTelemetry logs become Loki entries. Labels
// always come from the hints, as in the contrib Loki translator.
type EntryOptions struct {
	// DefaultLabelsEnabled says which default labels to add. A label that
	// isn't in the map is added, so a nil map adds all of them.
	DefaultLabelsEnabled map[string]bool

	// StructuredMetadata sends resource and record attributes that aren't
	// labels as structured metadata, and the body as the line. When false,
	// the attributes are encoded into the line, as JSON unless a
	// "loki.format" hint says otherwise. With StructuredMetadata, a
	// "loki.format" hint still encodes the line.
	StructuredMetadata bool
}

// NoDefaultLabels disables every default label.
func NoDefaultLabels() map[string]bool {
	return map[string]bool{
		DefaultLabelExporter: false,
		DefaultLabelJob:      false,
		DefaultLabelInstance: false,
		DefaultLabelLevel:    false,
	}
}

// FromLogs converts every log record in ld, and calls fn with each entry, or
// with the error if a record can't be converted.
func (o EntryOptions) FromLogs(ld plog.Logs, fn func(loki.Entry, error)) {
	rls := ld.ResourceLogs()
	for i := range rls.Len() {
		resource := rls.At(i).Resource()
		sls := rls.At(i).ScopeLogs()
		for j := range sls.Len() {
			scope := sls.At(j).Scope()
			records := sls.At(j).LogRecords()
			for k := range records.Len() {
				fn(o.fromLogRecord(records.At(k), resource, scope))
			}
		}
	}
}

// fromLogRecord converts a log record into a Loki entry.
func (o EntryOptions) fromLogRecord(lr plog.LogRecord, resource pcommon.Resource, scope pcommon.InstrumentationScope) (loki.Entry, error) {
	entry, err := loki_translator.LogToLokiEntry(lr, resource, scope, o.DefaultLabelsEnabled)
	if err != nil {
		return loki.Entry{}, err
	}
	out := loki.Entry{Labels: entry.Labels, Entry: *entry.Entry}

	if o.StructuredMetadata {
		if !hasFormatHint(lr, resource) {
			out.Line = lr.Body().AsString()
		}
		out.StructuredMetadata = o.structuredMetadata(lr, resource)
	}
	return out, nil
}

// structuredMetadata returns the attributes which LogToLokiEntry didn't turn
// into labels, resource attributes first.
func (o EntryOptions) structuredMetadata(lr plog.LogRecord, resource pcommon.Resource) push.LabelsAdapter {
	resourceLabels := hintNames(resource.Attributes(), hintResourceLabels)
	for name := range hintNames(lr.Attributes(), hintResourceLabels) {
		resourceLabels[name] = struct{}{}
	}
	recordLabels := hintNames(lr.Attributes(), hintAttributeLabels)
	if o.levelEnabled() && lr.SeverityNumber() != plog.SeverityNumberUnspecified {
		// The translator uses the level attribute as a label, adding it if needed.
		recordLabels[DefaultLabelLevel] = struct{}{}
	}

	sm := appendMetadata(nil, resource.Attributes(), resourceLabels)
	return appendMetadata(sm, lr.Attributes(), recordLabels)
}

// appendMetadata appends the attributes in attrs that are neither labels nor
// hints to sm.
func appendMetadata(sm push.LabelsAdapter, attrs pcommon.Map, labels map[string]struct{}) push.LabelsAdapter {
	for k, v := range attrs.All() {
		if _, isLabel := labels[k]; !isLabel && !isHint(k) {
			sm = append(sm, push.LabelAdapter{Name: k, Value: v.AsString()})
		}
	}
	return sm
}

func (o EntryOptions) levelEnabled() bool {
	enabled, ok := o.DefaultLabelsEnabled[DefaultLabelLevel]
	return !ok || enabled
}

func hasFormatHint(lr plog.LogRecord, resource pcommon.Resource) bool {
	_, onRecord := lr.Attributes().Get(hintFormat)
	_, onResource := resource.Attributes().Get(hintFormat)
	return onRecord || onResource
}

// hintNames returns the attribute names a hint lists. Like the translator, it
// accepts a comma-separated string or a list of strings.
func hintNames(attrs pcommon.Map, hint string) map[string]struct{} {
	names := map[string]struct{}{}
	v, ok := attrs.Get(hint)
	if !ok {
		return names
	}
	switch v.Type() {
	case pcommon.ValueTypeSlice:
		for i := range v.Slice().Len() {
			names[strings.TrimSpace(v.Slice().At(i).AsString())] = struct{}{}
		}
	default:
		for _, name := range strings.Split(v.AsString(), ",") {
			names[strings.TrimSpace(name)] = struct{}{}
		}
	}
	return names
}

func isHint(key string) bool {
	switch key {
	case hintAttributeLabels, hintResourceLabels, hintFormat, hintTenant:
		return true
	}
	return false
}

func sortedLabelNames(lset model.LabelSet) []string {
	names := make([]string, 0, len(lset))
	for name := range lset {
		names = append(names, string(name))
	}
	slices.Sort(names)
	return names
}
