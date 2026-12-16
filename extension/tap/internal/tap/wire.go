package tap

import (
	"errors"
	"fmt"
)

// The tap's gRPC protocol is one bidirectional call, described by hand, with
// no .proto file: each message is a frame, a tag byte and a payload. The
// payloads are the stock OTLP export requests, as protobuf, so both sides use
// the pdata marshalers, and the gRPC compression of configgrpc applies to them.
const (
	// ServiceName is the name of the gRPC service.
	ServiceName = "alloy.tap.v1.Tap"
	// MethodSession is the bidirectional call: the client sends a Configure
	// frame first, and others at any time; the tap sends what it records.
	MethodSession = "Session"
	// FullMethodSession is the call's full name, as a client invokes it.
	FullMethodSession = "/" + ServiceName + "/" + MethodSession
)

// Tag says what a frame holds.
type Tag byte

const (
	// TagTraces is an OTLP ExportTraceServiceRequest: the spans of the copy.
	TagTraces Tag = 1
	// TagLogs is an OTLP ExportLogsServiceRequest: the trace summaries.
	TagLogs Tag = 2
	// TagMetrics is an OTLP ExportMetricsServiceRequest: the tap's statistics.
	TagMetrics Tag = 3
	// TagConfigure is JSON: what the client wants to record. See Configure.
	TagConfigure Tag = 10
)

// Frame is one message of the call.
type Frame struct {
	Tag     Tag
	Payload []byte
}

// Configure is what a client sends, as JSON, first and whenever it wants to
// change what it records. It applies to its own stream only.
type Configure struct {
	// Processors are the settings of the processors to apply to the copy, by
	// name, as in the session file. Empty uses the session file's processors.
	Processors map[string]map[string]any `json:"processors,omitempty"`
	// Summaries asks for a summary of every trace, before the processors.
	Summaries bool `json:"summaries,omitempty"`
}

// Codec is the gRPC codec of the tap's call. It must be forced on both sides,
// because its messages are frames, not protobuf messages.
type Codec struct{}

// Name implements encoding.Codec. It is not registered globally.
func (Codec) Name() string { return "alloy-tap-frame" }

// Marshal implements encoding.Codec.
func (Codec) Marshal(v any) ([]byte, error) {
	f, ok := v.(*Frame)
	if !ok {
		return nil, fmt.Errorf("tap codec: can't marshal %T", v)
	}
	out := make([]byte, 1+len(f.Payload))
	out[0] = byte(f.Tag)
	copy(out[1:], f.Payload)
	return out, nil
}

// Unmarshal implements encoding.Codec.
func (Codec) Unmarshal(data []byte, v any) error {
	f, ok := v.(*Frame)
	if !ok {
		return fmt.Errorf("tap codec: can't unmarshal into %T", v)
	}
	if len(data) == 0 {
		return errors.New("tap codec: empty frame")
	}
	f.Tag = Tag(data[0])
	// data is only valid during the call, so the payload is copied.
	f.Payload = append([]byte(nil), data[1:]...)
	return nil
}
