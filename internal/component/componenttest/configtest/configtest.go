// Package configtest checks that a component's configuration means the same
// in Alloy syntax and in the OTel Engine's YAML.
//
// Each test case is a txtar file in a testdata directory, with these
// sections:
//
//   - alloy: the configuration in Alloy syntax.
//   - otel: the same configuration in the OTel Engine's YAML.
//   - output/error/alloy and output/error/otel: that side must fail with an
//     error containing this text. A side without one must succeed.
//
// When both sides succeed, they must give the same result, and the exact
// result given by [Expect], if there is one. See README.md for what each check
// covers.
package configtest

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/txtar"
	"gopkg.in/yaml.v3"

	"github.com/grafana/alloy/syntax/syntaxtest"
)

// File is one test case.
type File struct {
	Name    string // Base name, without .txtar.
	Comment string

	// Alloy and OTel are nil when the file has no such section.
	Alloy, OTel *string
	// AlloyError and OTelError are the expected errors, if any.
	AlloyError, OTelError string
}

// Files parses every *.txtar file in dir.
func Files(t *testing.T, dir string) []File {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(dir, "*.txtar"))
	require.NoError(t, err)
	require.NotEmpty(t, paths, "no *.txtar files in %s", dir)

	var files []File
	for _, path := range paths {
		a, err := txtar.ParseFile(path)
		require.NoError(t, err)

		f := File{
			Name:    strings.TrimSuffix(filepath.Base(path), ".txtar"),
			Comment: strings.TrimSpace(string(a.Comment)),
		}
		for _, section := range a.Files {
			data := string(section.Data)
			switch section.Name {
			case "alloy":
				f.Alloy = &data
			case "otel":
				f.OTel = &data
			case "output/error/alloy":
				f.AlloyError = strings.TrimSpace(data)
			case "output/error/otel":
				f.OTelError = strings.TrimSpace(data)
			default:
				t.Fatalf("%s: unknown section %q", path, section.Name)
			}
		}
		require.False(t, f.Alloy == nil && f.OTel == nil, "%s has neither an alloy nor an otel section", path)
		require.False(t, f.AlloyError != "" && f.Alloy == nil, "%s has output/error/alloy but no alloy section", path)
		require.False(t, f.OTelError != "" && f.OTel == nil, "%s has output/error/otel but no otel section", path)
		files = append(files, f)
	}
	return files
}

// Kind says how the otel side is decoded, and what of the alloy side it's
// compared with. See [Upstream] and [Native].
type Kind[T any] struct {
	// decodeOTel decodes an otel section.
	decodeOTel func(conf map[string]any) (any, error)
	// fromAlloy returns what decodeOTel's result is compared with.
	fromAlloy func(args T) (any, error)
	// marshalOTel, if set, turns decodeOTel's result back into settings, for
	// the check that every upstream setting is tested or [NotInAlloy].
	marshalOTel func(cfg any) (map[string]any, error)
	// checkOTelRequired is whether the otel side must require the same
	// settings as the alloy side.
	checkOTelRequired bool
}

// Option changes how [Run] works.
type Option func(*options)

type options struct {
	syntax     []syntaxtest.Option
	expect     map[string]any               // File -> exact result.
	notInAlloy map[string]string            // Upstream setting path -> reason.
	ignore     map[string]map[string]string // File -> Go field path -> reason.
}

// Syntax passes options to syntaxtest.TestDecode, which runs the alloy
// sections.
func Syntax(opts ...syntaxtest.Option) Option {
	return func(o *options) { o.syntax = append(o.syntax, opts...) }
}

// Expect gives the exact result of file, the txtar file's name without
// .txtar: the upstream config for an [Upstream] component, or the config for
// a [Native] one. Both of the file's sections must give it.
//
// Comparing the two sections can't catch a value that's wrong on both, so
// defaults.txtar and every_setting.txtar must have an Expect, and the coverage
// check counts only files that have one: every setting is then pinned to an
// exact value.
func Expect(file string, value any) Option {
	return func(o *options) { o.expect[file] = value }
}

// NotInAlloy records that Alloy doesn't support the upstream setting at path,
// such as protocols.grpc.auth, or anything below it, and why. Every other
// setting that upstream's config has must be set in some otel section.
func NotInAlloy(path, reason string) Option {
	return func(o *options) { o.notInAlloy[path] = reason }
}

// Ignore is like [IgnoreIn], for every file.
func Ignore(path, reason string) Option {
	return IgnoreIn("", path, reason)
}

// IgnoreIn leaves the Go field at path, such as ClientConfig.Keepalive, out of
// the comparison of file's alloy and otel sections, because Alloy can't be
// matched there in YAML, and records why.
func IgnoreIn(file, path, reason string) Option {
	return func(o *options) {
		if o.ignore[file] == nil {
			o.ignore[file] = map[string]string{}
		}
		o.ignore[file][path] = reason
	}
}

// Run checks every *.txtar file in dir. T is the component's arguments type.
func Run[T any](t *testing.T, dir string, kind Kind[T], opts ...Option) {
	t.Helper()

	o := options{expect: map[string]any{}, notInAlloy: map[string]string{}, ignore: map[string]map[string]string{}}
	for _, opt := range opts {
		opt(&o)
	}
	files := Files(t, dir)
	checkExpectFiles(t, files, o)

	ignoreFor := func(file string) map[string]string {
		ignore := maps.Clone(o.ignore[""])
		if ignore == nil {
			ignore = map[string]string{}
		}
		maps.Copy(ignore, o.ignore[file])
		return ignore
	}

	// The otel side of each file, decoded by the OTel Engine.
	otel := map[string]any{}
	var validOTel []map[string]any
	for _, f := range files {
		if f.OTel == nil {
			continue
		}
		t.Run(f.Name+"/otel", func(t *testing.T) {
			conf, err := parseYAML(*f.OTel)
			require.NoError(t, err)
			result, err := kind.decodeOTel(conf)
			if f.OTelError != "" {
				require.ErrorContains(t, err, f.OTelError)
				return
			}
			require.NoError(t, err)
			otel[f.Name] = result
			validOTel = append(validOTel, conf)
			if expected, ok := o.expect[f.Name]; ok {
				if diff := compare(expected, result, ignoreFor(f.Name)); diff != "" {
					t.Errorf("the otel section of %s.txtar doesn't give its Expect value (-expect +otel):\n%s", f.Name, diff)
				}
			}
		})
	}

	// The alloy side, run by syntaxtest so that coverage and required
	// settings are checked too.
	var (
		cases      []syntaxtest.Case[T]
		validAlloy []string
	)
	for _, f := range files {
		if f.Alloy == nil {
			continue
		}
		if f.AlloyError == "" {
			validAlloy = append(validAlloy, *f.Alloy)
		}
		expected, hasExpect := o.expect[f.Name]
		cases = append(cases, syntaxtest.Case[T]{
			Name:         f.Name + "/alloy",
			Config:       *f.Alloy,
			Error:        f.AlloyError,
			SkipCoverage: !hasExpect,
			Check: func(t *testing.T, args T) {
				actual, err := kind.fromAlloy(args)
				require.NoError(t, err)
				if hasExpect {
					if diff := compare(expected, actual, ignoreFor(f.Name)); diff != "" {
						t.Errorf("the alloy section of %s.txtar doesn't give its Expect value (-expect +alloy):\n%s", f.Name, diff)
					}
				}
				if fromOTel, ok := otel[f.Name]; ok {
					if diff := compare(fromOTel, actual, ignoreFor(f.Name)); diff != "" {
						t.Errorf("the alloy and otel sections of %s.txtar give different results (-otel +alloy):\n%s", f.Name, diff)
					}
				}
			},
		})
	}
	if len(cases) > 0 {
		syntaxtest.TestDecode(t, cases, o.syntax...)
	}

	if kind.marshalOTel != nil {
		checkNotInAlloy(t, files, otel, kind.marshalOTel, o)
	}
	if kind.checkOTelRequired {
		checkOTelRequired[T](t, validAlloy, validOTel, kind.decodeOTel)
	}
}

// checkExpectFiles checks that defaults and every_setting have an Expect, and
// that every Expect is for a file that exists.
func checkExpectFiles(t *testing.T, files []File, o options) {
	t.Helper()
	names := map[string]bool{}
	for _, f := range files {
		names[f.Name] = true
	}
	for _, name := range []string{"defaults", "every_setting"} {
		if _, ok := o.expect[name]; !ok {
			t.Errorf("%s.txtar needs an Expect value", name)
		}
	}
	for name := range o.expect {
		if !names[name] {
			t.Errorf("Expect is for %s.txtar, which doesn't exist", name)
		}
	}
}

// compare returns how actual differs from expected, or "" if they're the
// same. It compares unexported fields too, which is where configoptional keeps
// its value, but not the Go fields at the paths in ignore, nor fields that
// hold state from decoding rather than config, such as confighttp's
// deprecation warnings. Two configoptional values without a value are equal,
// even if one has defaults: either way, the setting is off.
func compare(expected, actual any, ignore map[string]string) string {
	type optional interface{ HasValue() bool }
	return cmp.Diff(expected, actual,
		cmp.Exporter(func(reflect.Type) bool { return true }),
		cmp.FilterValues(func(x, y optional) bool { return !x.HasValue() && !y.HasValue() },
			cmp.Comparer(func(optional, optional) bool { return true })),
		cmp.FilterPath(func(p cmp.Path) bool {
			var fields []string
			for _, step := range p {
				if sf, ok := step.(cmp.StructField); ok {
					fields = append(fields, sf.Name())
				}
			}
			if len(fields) == 0 {
				return false
			}
			if fields[len(fields)-1] == "deprecationWarnings" {
				return true
			}
			_, ok := ignore[strings.Join(fields, ".")]
			return ok
		}, cmp.Ignore()),
	)
}

// Diff returns how two upstream configs differ, or "" if they mean the same.
// It's the comparison [Run] uses. ignore maps the Go field paths to leave out,
// such as ClientConfig.Keepalive, to why.
func Diff(expected, actual any, ignore map[string]string) string {
	return compare(expected, actual, ignore)
}

// parseYAML parses an otel section into a map, as confmap expects it.
func parseYAML(src string) (map[string]any, error) {
	conf := map[string]any{}
	if err := yaml.Unmarshal([]byte(src), &conf); err != nil {
		return nil, err
	}
	return conf, nil
}

// checkNotInAlloy checks that every upstream setting is set in some otel
// section, or is [NotInAlloy]. Upstream's settings are found by marshaling the
// otel side of each file with an Expect, so a setting that a new upstream
// version adds shows up as one that no file sets.
func checkNotInAlloy(t *testing.T, files []File, otel map[string]any, marshal func(any) (map[string]any, error), o options) {
	t.Helper()

	set := map[string]bool{}
	for _, f := range files {
		if f.OTel == nil {
			continue
		}
		conf, err := parseYAML(*f.OTel)
		require.NoError(t, err)
		settingPaths(conf, "", set)
	}

	upstream := map[string]bool{}
	for name := range o.expect {
		cfg, ok := otel[name]
		if !ok {
			continue
		}
		conf, err := marshal(cfg)
		require.NoError(t, err)
		settingPaths(conf, "", upstream)
	}

	if missing := unsetUpstream(set, upstream, o.notInAlloy); len(missing) > 0 {
		t.Errorf("no otel section sets these upstream settings; set them in a file with an Expect, or use NotInAlloy:\n  %s",
			strings.Join(missing, "\n  "))
	}
	for path := range o.notInAlloy {
		if set[path] {
			t.Errorf("NotInAlloy(%q), but an otel section sets it", path)
		}
	}
}

// unsetUpstream returns the upstream settings that aren't in set, or below a
// NotInAlloy path, sorted. Lists count as one setting.
func unsetUpstream(set, upstream map[string]bool, notInAlloy map[string]string) []string {
	var missing []string
	for path := range upstream {
		if !set[path] && !underAny(path, notInAlloy) {
			missing = append(missing, path)
		}
	}
	slices.Sort(missing)
	return missing
}

// settingPaths adds the path of every setting in conf to out, such as
// "protocols" and "protocols.grpc".
func settingPaths(conf map[string]any, prefix string, out map[string]bool) {
	for k, v := range conf {
		path := prefix + k
		out[path] = true
		if m, ok := v.(map[string]any); ok {
			settingPaths(m, path+".", out)
		}
	}
}

// underAny reports whether path is one of paths or below one.
func underAny(path string, paths map[string]string) bool {
	for p := range paths {
		if path == p || strings.HasPrefix(path, p+".") {
			return true
		}
	}
	return false
}

// checkOTelRequired checks that removing a setting from a valid otel section
// makes decoding fail because it's missing exactly when removing it from a
// valid alloy section does, for the settings both sides have.
func checkOTelRequired[T any](t *testing.T, alloy []string, otel []map[string]any, decode func(map[string]any) (any, error)) {
	t.Helper()

	alloyRequired, err := syntaxtest.RequiredSettings[T](alloy)
	require.NoError(t, err)

	otelRequired := map[string]bool{}
	for _, conf := range otel {
		removeEach(conf, "", func(path string) {
			_, err := decode(conf)
			name := path[strings.LastIndex(path, ".")+1:]
			missing := err != nil && strings.Contains(err.Error(), fmt.Sprintf("missing required setting %q", name))
			otelRequired[path] = otelRequired[path] || missing
		})
	}

	var problems []string
	for path, required := range otelRequired {
		if alloyRequired, ok := alloyRequired[path]; ok && alloyRequired != required {
			problems = append(problems, fmt.Sprintf("%s: required in Alloy syntax: %t, in the OTel Engine: %t", path, alloyRequired, required))
		}
	}
	slices.Sort(problems)
	if len(problems) > 0 {
		t.Errorf("Alloy syntax and the OTel Engine require different settings:\n  %s", strings.Join(problems, "\n  "))
	}
}

// removeEach removes each setting of m in turn, and calls try with its path
// while it's removed. It recurses into blocks and lists of blocks, whose
// elements share a path.
func removeEach(m map[string]any, prefix string, try func(path string)) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v := m[k]
		path := prefix + k
		delete(m, k)
		try(path)
		m[k] = v

		switch v := v.(type) {
		case map[string]any:
			removeEach(v, path+".", try)
		case []any:
			for _, elem := range v {
				if em, ok := elem.(map[string]any); ok {
					removeEach(em, path+".", try)
				}
			}
		}
	}
}
