package native

import (
	"context"
	"errors"
	"reflect"
	"unsafe"

	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/plog"

	"github.com/grafana/alloy/internal/component/common/loki"
)

// The collector doesn't connect components directly. It wraps the consumer
// it passes to each one, so a receiver can't see that the next component is
// native and could take Loki batches as they are. [unwrap] looks through those
// wrappers to find native components.
//
// passThrough lists the collector's wrappers that only pass data on, by
// package path and type name, with the fields that hold the next consumers.
// None of them changes the data:
//   - obsLogs counts items and bytes, if pipeline telemetry is on.
//   - logsConsumer fans out to several consumers.
//   - capabilitiesNode and capLogs report whether the pipeline changes data.
//   - refLogs counts references to pooled pdata.
//
// The types are internal to the collector, so a collector update can rename
// them. The data then takes the OTLP path, which is lossless but slower, and
// TestEndToEnd fails until this table is updated.
var passThrough = map[typeName][]string{
	{"go.opentelemetry.io/collector/service/internal/obsconsumer", "obsLogs"}:        {"consumer"},
	{"go.opentelemetry.io/collector/internal/fanoutconsumer", "logsConsumer"}:        {"mutable", "readonly"},
	{"go.opentelemetry.io/collector/service/internal/graph", "capabilitiesNode"}:     {"baseConsumer"},
	{"go.opentelemetry.io/collector/service/internal/capabilityconsumer", "capLogs"}: {"Logs"},
	{"go.opentelemetry.io/collector/service/internal/refconsumer", "refLogs"}:        {"consumer"},
}

type typeName struct{ pkgPath, name string }

// nativeConsumer is a native component that takes Loki batches without
// translation.
type nativeConsumer interface {
	consumer.Logs
	loki.Consumer
}

// unwrap splits next into native components, which take Loki batches, and
// the consumers that need OTLP.
//
// It only looks through a wrapper when a native component is behind it.
// Branches without one stay as they are, so OTel components keep the
// collector's wrappers, such as its telemetry.
func unwrap(next consumer.Logs) (native []nativeConsumer, otel []consumer.Logs) {
	if n, ok := next.(nativeConsumer); ok {
		return []nativeConsumer{n}, nil
	}
	children, ok := wrapped(next)
	if !ok {
		return nil, []consumer.Logs{next}
	}
	for _, child := range children {
		n, o := unwrap(child)
		native, otel = append(native, n...), append(otel, o...)
	}
	if len(native) == 0 {
		return nil, []consumer.Logs{next}
	}
	return native, otel
}

// wrapped returns the consumers that c passes data to, if c is in
// [passThrough].
func wrapped(c consumer.Logs) ([]consumer.Logs, bool) {
	v := reflect.ValueOf(c)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil, false
		}
		v = v.Elem()
	} else {
		// Make a copy that can be addressed, to read unexported fields.
		cp := reflect.New(v.Type()).Elem()
		cp.Set(v)
		v = cp
	}
	if v.Kind() != reflect.Struct {
		return nil, false
	}
	fields, ok := passThrough[typeName{v.Type().PkgPath(), v.Type().Name()}]
	if !ok {
		return nil, false
	}

	var children []consumer.Logs
	for _, name := range fields {
		f := v.FieldByName(name)
		if !f.IsValid() {
			return nil, false // The type changed.
		}
		f = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()

		values := []reflect.Value{f}
		if f.Kind() == reflect.Slice {
			values = values[:0]
			for i := range f.Len() {
				values = append(values, f.Index(i))
			}
		}
		for _, value := range values {
			if value.Kind() == reflect.Interface && value.IsNil() {
				return nil, false
			}
			child, ok := value.Interface().(consumer.Logs)
			if !ok {
				return nil, false // The type changed.
			}
			children = append(children, child)
		}
	}
	return children, true
}

// fanoutLogs sends ld to each consumer the way the collector's fanout does:
// a consumer that changes data gets its own copy, unless it's the only one
// that sees ld.
func fanoutLogs(ctx context.Context, consumers []consumer.Logs, ld plog.Logs) error {
	if len(consumers) == 1 {
		return consumers[0].ConsumeLogs(ctx, ld)
	}

	var mutable, readonly []consumer.Logs
	for _, c := range consumers {
		if c.Capabilities().MutatesData {
			mutable = append(mutable, c)
		} else {
			readonly = append(readonly, c)
		}
	}

	var errs []error
	for i, c := range mutable {
		data := ld
		if i < len(mutable)-1 || len(readonly) > 0 {
			data = plog.NewLogs()
			ld.CopyTo(data)
		}
		errs = append(errs, c.ConsumeLogs(ctx, data))
	}
	if len(readonly) > 1 {
		ld.MarkReadOnly()
	}
	for _, c := range readonly {
		errs = append(errs, c.ConsumeLogs(ctx, ld))
	}
	return errors.Join(errs...)
}
