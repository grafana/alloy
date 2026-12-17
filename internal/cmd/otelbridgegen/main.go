// Command otelbridgegen generates an otelcol receiver 1:1 from its upstream
// config. Run it through go generate from the component package:
//
//	//go:generate go run github.com/grafana/alloy/internal/cmd/otelbridgegen
//
// It reads the package's bridge.Receiver[C] literal and C from source
// (go/packages, go/types) and writes bridge_gen.go. It never compiles the
// package, and it reads the existing bridge_gen.go as an empty stub, so a
// stale one can't stop it from regenerating.
package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

type spec struct {
	pkg       *types.Package
	config    *types.Named
	factory   *types.Func
	name      string
	stability *types.Const
	signals   int64
	unexposed map[string]string
	modDir    string // module root, for the converter's location
}

const (
	genFile      = "bridge_gen.go"
	converterDir = "internal/converter/internal/otelcolconvert"
)

// field is one upstream field. toAlloy wraps an upstream value expression in
// the conversion to the Alloy type.
type field struct {
	goName, key, typ, enc string
	toAlloy               func(string) string
}

// output is what one run writes.
type output struct {
	component, converter []byte
	converterName        string // file name inside the converter directory
}

func main() {
	if err := run(".", ""); err != nil {
		fmt.Fprintln(os.Stderr, "otelbridgegen:", err)
		os.Exit(1)
	}
}

// run writes bridge_gen.go into dir and the converter into convDir, which
// defaults to the module's otelcolconvert package.
func run(dir, convDir string) error {
	out, modDir, err := generateDir(dir)
	if err != nil {
		return err
	}
	if convDir == "" {
		convDir = filepath.Join(modDir, converterDir)
	}
	if err := os.WriteFile(filepath.Join(dir, genFile), out.component, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(convDir, out.converterName), out.converter, 0o644)
}

// generateDir returns the generated files for the package in dir and the
// module root.
func generateDir(dir string) (output, string, error) {
	s, err := load(dir)
	if err != nil {
		return output{}, "", err
	}
	out, err := generate(s)
	return out, s.modDir, err
}

func load(dir string) (*spec, error) {
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedModule,
		Dir:  dir,
		ParseFile: func(fset *token.FileSet, filename string, src []byte) (*ast.File, error) {
			if filepath.Base(filename) == genFile {
				// Keep only the package clause, so a stale file can't affect loading.
				f, err := parser.ParseFile(fset, filename, src, parser.PackageClauseOnly)
				if err != nil {
					return nil, err
				}
				return &ast.File{Name: f.Name, Package: f.Package}, nil
			}
			return parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
		},
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		return nil, err
	}
	if len(pkgs) != 1 || pkgs[0].Types == nil {
		return nil, fmt.Errorf("expected one package in %s", dir)
	}
	p := pkgs[0]
	if p.Module == nil {
		return nil, fmt.Errorf("%s isn't in a module", dir)
	}
	s := &spec{pkg: p.Types, unexposed: map[string]string{}, modDir: p.Module.Dir}
	var lit *ast.CompositeLit
	for _, f := range p.Syntax {
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			named, ok := p.TypesInfo.TypeOf(cl).(*types.Named)
			isReceiver := ok && named.Origin().Obj().Name() == "Receiver" && named.Obj().Pkg() != nil &&
				strings.HasSuffix(named.Obj().Pkg().Path(), "/otelcol/bridge") && named.TypeArgs().Len() == 1
			if isReceiver {
				if lit != nil {
					err = errors.New("more than one bridge.Receiver in the package")
				}
				lit = cl
				s.config, _ = named.TypeArgs().At(0).(*types.Named)
			}
			return true
		})
	}
	if err != nil {
		return nil, err
	}
	if lit == nil {
		return nil, errors.New("no bridge.Receiver literal in the package")
	}
	if s.config == nil {
		return nil, errors.New("bridge.Receiver's type argument must be a named upstream config type")
	}
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return nil, errors.New("bridge.Receiver fields must be keyed")
		}
		switch key := kv.Key.(*ast.Ident).Name; key {
		case "Name":
			s.name = constString(p.TypesInfo, kv.Value)
		case "Stability":
			s.stability, _ = uses[*types.Const](p.TypesInfo, kv.Value)
		case "Factory":
			s.factory, _ = uses[*types.Func](p.TypesInfo, kv.Value)
		case "Signals":
			if tv := p.TypesInfo.Types[kv.Value]; tv.Value != nil && tv.Value.Kind() == constant.Int {
				s.signals, _ = constant.Int64Val(tv.Value)
			}
		case "Unexposed":
			cl, ok := kv.Value.(*ast.CompositeLit)
			if !ok {
				return nil, errors.New("bridge.Receiver.Unexposed must be a map literal")
			}
			for _, e := range cl.Elts {
				ekv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					return nil, errors.New("bridge.Receiver.Unexposed entries must be key: value")
				}
				k, v := constString(p.TypesInfo, ekv.Key), constString(p.TypesInfo, ekv.Value)
				if k == "" || strings.TrimSpace(v) == "" {
					return nil, errors.New("bridge.Receiver.Unexposed keys and reasons must be non-empty string constants")
				}
				s.unexposed[k] = v
			}
		default:
			return nil, fmt.Errorf("unknown bridge.Receiver field %s", key)
		}
	}
	if s.name == "" || s.stability == nil || s.factory == nil || s.signals == 0 {
		return nil, errors.New("bridge.Receiver needs Name, Stability, Factory and Signals as constants (Factory as pkg.NewFactory)")
	}
	return s, nil
}

func constString(info *types.Info, e ast.Expr) string {
	tv, ok := info.Types[e]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return ""
	}
	return constant.StringVal(tv.Value)
}

// uses returns the object a pkg.Name selector refers to.
func uses[T types.Object](info *types.Info, e ast.Expr) (T, bool) {
	var zero T
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return zero, false
	}
	obj, ok := info.Uses[sel.Sel].(T)
	return obj, ok
}

// fields maps each upstream field to an Alloy attribute and its confmap encoding.
func fields(s *spec) ([]field, error) {
	st := s.config.Underlying().(*types.Struct)
	var out []field
	var errs []string
	used := map[string]bool{}
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		key, opts, _ := strings.Cut(reflect.StructTag(st.Tag(i)).Get("mapstructure"), ",")
		if key == "-" || (!f.Exported() && !f.Anonymous()) {
			continue
		}
		if strings.Contains(opts, "squash") {
			errs = append(errs, fmt.Sprintf("upstream field %s is squashed, which isn't supported yet", f.Name()))
			continue
		}
		if key == "" {
			errs = append(errs, fmt.Sprintf("upstream field %s has no mapstructure name, which isn't supported", f.Name()))
			continue
		}
		if _, ok := s.unexposed[key]; ok {
			used[key] = true
			continue
		}
		fl := field{goName: f.Name(), key: key, toAlloy: func(e string) string { return e }}
		if n, ok := f.Type().(*types.Named); ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "time" && n.Obj().Name() == "Duration" {
			fl.typ, fl.enc = "time.Duration", "a."+f.Name()+".String()"
		} else if b, ok := f.Type().Underlying().(*types.Basic); ok && b.Info()&(types.IsBoolean|types.IsString|types.IsNumeric) != 0 {
			fl.typ, fl.enc = b.Name(), encodeBasic("a."+f.Name(), b)
			if !types.Identical(f.Type(), b) {
				// A named upstream type, such as type Mode string.
				fl.toAlloy = func(e string) string { return b.Name() + "(" + e + ")" }
			}
		} else {
			errs = append(errs, fmt.Sprintf("upstream field %q is a %s, which isn't supported yet: add it to Unexposed with a reason", key, f.Type()))
			continue
		}
		out = append(out, fl)
	}
	for key := range s.unexposed {
		if !used[key] {
			errs = append(errs, fmt.Sprintf("stale Unexposed entry %q: upstream has no such field", key))
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return nil, fmt.Errorf("%d problems:\n  %s", len(errs), strings.Join(errs, "\n  "))
	}
	return out, nil
}

func encodeBasic(expr string, b *types.Basic) string {
	switch {
	case b.Info()&(types.IsBoolean|types.IsString) != 0:
		return expr
	case b.Info()&types.IsUnsigned != 0:
		return "uint64(" + expr + ")"
	case b.Info()&types.IsInteger != 0:
		return "int64(" + expr + ")"
	}
	return "float64(" + expr + ")"
}

// signals are the output block attributes and their otelcol.ConsumerArguments
// fields. The bits match bridge.Logs, bridge.Metrics and bridge.Traces.
var signals = []struct {
	bit        int64
	field, key string
}{{1, "Logs", "logs"}, {2, "Metrics", "metrics"}, {4, "Traces", "traces"}}

func generate(s *spec) (output, error) {
	fs, err := fields(s)
	if err != nil {
		return output{}, err
	}
	up := s.config.Obj().Pkg()
	cfgName := up.Name() + "." + s.config.Obj().Name()
	factory := s.factory.Pkg().Name() + "." + s.factory.Name()
	var defaults, attrs, encode, consumerFields, consumers strings.Builder
	for _, f := range fs {
		fmt.Fprintf(&defaults, "\targs.%s = %s\n", f.goName, f.toAlloy("def."+f.goName))
		fmt.Fprintf(&attrs, "\t%s %s `alloy:\"%s,attr,optional\"`\n", f.goName, f.typ, f.key)
		fmt.Fprintf(&encode, "\tm[%q] = %s\n", f.key, f.enc)
	}
	for _, sig := range signals {
		if s.signals&sig.bit != 0 {
			fmt.Fprintf(&consumerFields, "\t%s []otelcol.Consumer `alloy:\"%s,attr,optional\"`\n", sig.field, sig.key)
			fmt.Fprintf(&consumers, "\t\t%s: args.Output.%s,\n", sig.field, sig.field)
		}
	}
	// gofmt sorts the upstream imports into the fixed group.
	imports := "\t" + strconv.Quote(up.Path()) + "\n"
	if s.factory.Pkg() != up {
		imports += "\t" + strconv.Quote(s.factory.Pkg().Path()) + "\n"
	}
	if strings.Contains(attrs.String(), "time.Duration") {
		imports = "\t\"time\"\n\n" + imports
	}
	src := fmt.Sprintf(tmpl, s.pkg.Name(), imports,
		factory, cfgName, defaults.String(),
		cfgName, cfgName, factory,
		s.name, attrs.String(), consumerFields.String(),
		s.name, s.stability.Pkg().Name()+"."+s.stability.Name(), factory,
		consumers.String(), encode.String())
	component, err := format.Source([]byte(src))
	if err != nil {
		return output{}, fmt.Errorf("formatting %s: %w", genFile, err)
	}
	converter, err := generateConverter(s, fs)
	if err != nil {
		return output{}, err
	}
	return output{component: component, converter: converter, converterName: "converter_" + up.Name() + "_gen.go"}, nil
}

const tmpl = `// Code generated by otelbridgegen. DO NOT EDIT.

package %s

import (
%s	alloycomponent "github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	otelcolCfg "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/receiver"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/syntax"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/pipeline"
)

// SetToDefault implements syntax.Defaulter. It starts from the upstream defaults.
func (args *Arguments) SetToDefault() {
	*args = Arguments{}
	args.DebugMetrics.SetToDefault()
	def := %s().CreateDefaultConfig().(*%s)
%s}

// Convert returns the upstream config, validated the way the collector does
// so upstream Validate's own defaults reach the factory. An error returns an
// untyped nil, so a nil *%s never ends up inside the interface.
func (args Arguments) Convert() (component.Config, error) {
	cfg, err := bridge.Decode[%s](%s(), encodeArguments(args))
	if err != nil {
		return nil, err
	}
	if err := confmap.Validate(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Arguments configures %s. Each attribute is the upstream field of the same name.
type Arguments struct {
%s
	// DebugMetrics configures component internal metrics.
	DebugMetrics otelcolCfg.DebugMetricsArguments ` + "`alloy:\"debug_metrics,block,optional\"`" + `

	// Output configures where to send received data.
	Output *ConsumerArguments ` + "`alloy:\"output,block\"`" + `
}

// ConsumerArguments lists where to send received data.
type ConsumerArguments struct {
%s}

func init() {
	alloycomponent.Register(alloycomponent.Registration{
		Name:      %q,
		Stability: %s,
		Args:      Arguments{},
		Build: func(opts alloycomponent.Options, args alloycomponent.Arguments) (alloycomponent.Component, error) {
			return receiver.New(opts, %s(), args.(Arguments))
		},
	})
}

var (
	_ receiver.Arguments = (*Arguments)(nil)
	_ syntax.Defaulter   = (*Arguments)(nil)
	_ syntax.Validator   = (*Arguments)(nil)
)

// Validate implements syntax.Validator with upstream's validation.
func (args Arguments) Validate() error {
	_, err := args.Convert()
	return err
}

func (args Arguments) DebugMetricsConfig() otelcolCfg.DebugMetricsArguments {
	return args.DebugMetrics
}

func (args Arguments) Exporters() map[pipeline.Signal]map[component.ID]component.Component {
	return nil
}

func (args Arguments) Extensions() map[component.ID]component.Component {
	return nil
}

func (args Arguments) NextConsumers() *otelcol.ConsumerArguments {
	return &otelcol.ConsumerArguments{
%s	}
}

func encodeArguments(a Arguments) map[string]any {
	m := map[string]any{}
%s	return m
}
`
