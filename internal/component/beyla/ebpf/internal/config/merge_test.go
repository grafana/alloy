package config

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/otelcol"
)

func ptr[T any](v T) *T { return &v }

func TestMerge(t *testing.T) {
	tests := []struct {
		name string
		dst  Config
		src  Config
		want Config
	}{
		{
			name: "a later scalar wins",
			dst:  Config{LogLevel: "debug"},
			src:  Config{LogLevel: "info"},
			want: Config{LogLevel: "info"},
		},
		{
			name: "an unset scalar keeps the earlier value",
			dst:  Config{LogLevel: "debug"},
			src:  Config{},
			want: Config{LogLevel: "debug"},
		},
		{
			name: "a pointer set to a zero value wins",
			dst:  Config{Discovery: Discovery{ProcessContextPollInterval: ptr(time.Second)}},
			src:  Config{Discovery: Discovery{ProcessContextPollInterval: ptr(time.Duration(0))}},
			want: Config{Discovery: Discovery{ProcessContextPollInterval: ptr(time.Duration(0))}},
		},
		{
			name: "an unset pointer keeps the earlier value",
			dst:  Config{Exceptions: &Exceptions{Enabled: ptr(true)}},
			src:  Config{Exceptions: &Exceptions{}},
			want: Config{Exceptions: &Exceptions{Enabled: ptr(true)}},
		},
		{
			name: "pointer blocks merge field by field",
			dst:  Config{Exceptions: &Exceptions{Enabled: ptr(true)}},
			src:  Config{Exceptions: &Exceptions{Go: &GoExceptions{Panics: ptr(false)}}},
			want: Config{Exceptions: &Exceptions{Enabled: ptr(true), Go: &GoExceptions{Panics: ptr(false)}}},
		},
		{
			name: "blocks merge field by field",
			dst:  Config{Discovery: Discovery{PollInterval: time.Second}},
			src:  Config{Discovery: Discovery{MinProcessAge: time.Minute}},
			want: Config{Discovery: Discovery{PollInterval: time.Second, MinProcessAge: time.Minute}},
		},
		{
			name: "lists of blocks append in order",
			dst:  Config{Discovery: Discovery{Instrument: Services{{Name: "a"}}}},
			src:  Config{Discovery: Discovery{Instrument: Services{{Name: "b"}, {Name: "a"}}}},
			want: Config{Discovery: Discovery{Instrument: Services{{Name: "a"}, {Name: "b"}, {Name: "a"}}}},
		},
		{
			name: "lists of strings append without repeating",
			dst:  Config{Metrics: Metrics{Features: []string{"a", "b"}}},
			src:  Config{Metrics: Metrics{Features: []string{"b", "c"}}},
			want: Config{Metrics: Metrics{Features: []string{"a", "b", "c"}}},
		},
		{
			name: "lists of numbers are replaced",
			dst:  Config{Metrics: Metrics{Buckets: Buckets{DurationHistogram: []float64{1, 2}}}},
			src:  Config{Metrics: Metrics{Buckets: Buckets{DurationHistogram: []float64{5}}}},
			want: Config{Metrics: Metrics{Buckets: Buckets{DurationHistogram: []float64{5}}}},
		},
		{
			name: "maps merge by key and the later value wins",
			dst:  Config{Attributes: Attributes{ExtraGroupAttributes: map[string][]string{"a": {"x"}, "b": {"y"}}}},
			src:  Config{Attributes: Attributes{ExtraGroupAttributes: map[string][]string{"a": {"z"}, "c": {"w"}}}},
			want: Config{Attributes: Attributes{ExtraGroupAttributes: map[string][]string{"a": {"z"}, "b": {"y"}, "c": {"w"}}}},
		},
		{
			name: "selections merge by section",
			dst:  Config{Attributes: Attributes{Select: Selections{{Section: "a", Include: []string{"x"}}}}},
			src: Config{Attributes: Attributes{Select: Selections{
				{Section: "a", Include: []string{"x", "y"}, Exclude: []string{"z"}},
				{Section: "b", Include: []string{"w"}},
			}}},
			want: Config{Attributes: Attributes{Select: Selections{
				{Section: "a", Include: []string{"x", "y"}, Exclude: []string{"z"}},
				{Section: "b", Include: []string{"w"}},
			}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, Merge(&tt.dst, tt.src))
			require.Equal(t, tt.want, tt.dst)
		})
	}
}

func TestMerge_DoesNotShareWithSource(t *testing.T) {
	src := Config{
		Discovery:  Discovery{Instrument: Services{{Name: "a"}}},
		Attributes: Attributes{ExtraGroupAttributes: map[string][]string{"a": {"x"}}},
	}

	var dst Config
	require.NoError(t, Merge(&dst, src))

	src.Discovery.Instrument[0].Name = "changed"
	src.Attributes.ExtraGroupAttributes["a"][0] = "changed"

	require.Equal(t, "a", dst.Discovery.Instrument[0].Name)
	require.Equal(t, []string{"x"}, dst.Attributes.ExtraGroupAttributes["a"])
}

// TestMerge_SupportsEveryField walks the type of Config, so a field of a kind
// Merge can't handle fails here instead of at runtime.
func TestMerge_SupportsEveryField(t *testing.T) {
	var unsupported []string

	var walk func(typ reflect.Type, path string)
	walk = func(typ reflect.Type, path string) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice:
			walk(typ.Elem(), path)
		case reflect.Map:
			walk(typ.Elem(), path)
		case reflect.Struct:
			for i := range typ.NumField() {
				field := typ.Field(i)
				if !field.IsExported() {
					continue
				}
				walk(field.Type, path+"."+field.Name)
			}
		case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
			reflect.Float32, reflect.Float64, reflect.String:
		default:
			unsupported = append(unsupported, path+" ("+typ.String()+")")
		}
	}
	walk(reflect.TypeFor[Config](), "Config")

	require.Empty(t, unsupported, "Merge can't handle these fields; teach it how, or exclude them")
}

func TestEffective(t *testing.T) {
	instrument := func(name, port string) Discovery {
		return Discovery{Instrument: Services{{Name: name, OpenPorts: port}}}
	}
	fragments := func(configs ...Config) []Fragment {
		var out []Fragment
		for _, c := range configs {
			out = append(out, Fragment{Config: &c})
		}
		return out
	}

	tests := []struct {
		name    string
		args    Arguments
		want    Config
		wantErr string
	}{
		{
			name: "without configs the arguments are unchanged",
			args: Arguments{Config: Config{LogLevel: "info"}},
			want: Config{LogLevel: "info"},
		},
		{
			name: "configs merge in order and the inline configuration wins",
			args: Arguments{
				Config: Config{LogLevel: "warn", Discovery: instrument("c", "3")},
				Configs: fragments(
					Config{LogLevel: "debug", TracePrinter: "text", Discovery: instrument("a", "1")},
					Config{LogLevel: "info", Discovery: instrument("b", "2")},
				),
			},
			want: Config{
				LogLevel:     "warn",
				TracePrinter: "text",
				Discovery: Discovery{Instrument: Services{
					{Name: "a", OpenPorts: "1"}, {Name: "b", OpenPorts: "2"}, {Name: "c", OpenPorts: "3"},
				}},
			},
		},
		{
			name: "the merged result gets the defaults of a complete configuration",
			args: Arguments{Configs: fragments(Config{LogLevel: "info"})},
			want: Config{LogLevel: "info", TracePrinter: "disabled"},
		},
		{
			name: "a rule that spans the configs is checked on the merged result",
			args: Arguments{Configs: fragments(
				Config{Metrics: Metrics{Features: []string{"application"}}},
				Config{Discovery: instrument("a", "1")},
			)},
			want: Config{
				TracePrinter: "disabled",
				Metrics:      Metrics{Features: []string{"application"}},
				Discovery:    instrument("a", "1"),
			},
		},
		{
			name: "a rule that the merged result breaks fails",
			args: Arguments{Configs: fragments(
				Config{Metrics: Metrics{Features: []string{"application"}}},
			)},
			wantErr: "is required when application features are enabled",
		},
		{
			name:    "an empty config fails",
			args:    Arguments{Configs: []Fragment{{}}},
			wantErr: "configs[0] is empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.args.Effective()

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.want, got.Config)
			require.Empty(t, got.Configs)
		})
	}
}

func TestEffective_KeepsTheOutput(t *testing.T) {
	output := &otelcol.ConsumerArguments{}
	args := Arguments{Output: output, Configs: []Fragment{{Config: &Config{LogLevel: "info"}}}}

	got, err := args.Effective()

	require.NoError(t, err)
	require.Same(t, output, got.Output)
}
