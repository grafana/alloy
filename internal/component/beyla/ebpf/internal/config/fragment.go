package config

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/grafana/alloy/syntax/alloytypes"
)

// Fragment is the value a beyla.config component exports. It carries a
// validated configuration that beyla.ebpf merges into its own through the
// configs argument.
type Fragment struct {
	Config *Config
}

// AlloyCapsule marks Fragment as a capsule so Alloy syntax can pass it between
// components.
func (Fragment) AlloyCapsule() {}

// String describes the configuration in Alloy syntax, leaving out the settings
// that aren't set. The UI shows it where it shows the exports of beyla.config,
// for example in a variable.list that collects fragments. Secrets are replaced
// by (secret).
func (f Fragment) String() string {
	if f.Config == nil {
		return ""
	}

	var sb strings.Builder
	writeBody(&sb, reflect.ValueOf(f.Config).Elem(), 0)

	return strings.TrimRight(sb.String(), "\n")
}

var secretType = reflect.TypeFor[alloytypes.Secret]()

// writeBody writes the attributes and blocks of a struct that are set.
func writeBody(sb *strings.Builder, v reflect.Value, depth int) {
	indent := strings.Repeat("  ", depth)

	for i := range v.NumField() {
		tag, ok := v.Type().Field(i).Tag.Lookup("alloy")
		if !ok {
			continue
		}
		name, kind, _ := strings.Cut(tag, ",")
		kind, _, _ = strings.Cut(kind, ",")
		field := v.Field(i)

		switch kind {
		case "squash":
			writeBody(sb, field, depth)
		case "attr":
			// A pointer that is set counts, even to a zero value.
			if field.Kind() == reflect.Pointer && field.IsNil() || field.Kind() != reflect.Pointer && field.IsZero() {
				continue
			}
			fmt.Fprintf(sb, "%s%s = %s\n", indent, name, formatValue(field))
		case "block":
			if field.Kind() == reflect.Slice {
				for j := range field.Len() {
					writeBlock(sb, name, field.Index(j), depth)
				}
				continue
			}
			writeBlock(sb, name, field, depth)
		}
	}
}

func writeBlock(sb *strings.Builder, name string, v reflect.Value, depth int) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct || v.IsZero() {
		return
	}

	indent := strings.Repeat("  ", depth)
	fmt.Fprintf(sb, "%s%s {\n", indent, name)
	writeBody(sb, v, depth+1)
	fmt.Fprintf(sb, "%s}\n", indent)
}

func formatValue(v reflect.Value) string {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return "null"
		}
		v = v.Elem()
	}

	switch {
	case v.Type() == secretType:
		return "(secret)"
	case v.Type() == reflect.TypeFor[time.Duration]():
		return fmt.Sprintf("%q", v.Interface().(time.Duration).String())
	}

	switch v.Kind() {
	case reflect.String:
		return fmt.Sprintf("%q", v.String())
	case reflect.Slice:
		items := make([]string, v.Len())
		for i := range items {
			items[i] = formatValue(v.Index(i))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case reflect.Map:
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		items := make([]string, len(keys))
		for i, key := range keys {
			items[i] = fmt.Sprintf("%q = %s", key.String(), formatValue(v.MapIndex(key)))
		}
		return "{" + strings.Join(items, ", ") + "}"
	default:
		return fmt.Sprintf("%v", v.Interface())
	}
}

// ValidateFragment validates the arguments of a beyla.config component. It
// applies the rules that only depend on the fragment itself; the rules that
// depend on the whole configuration run on the merged result.
func (c *Config) ValidateFragment() error {
	if err := c.unsupportedInFragment(); err != nil {
		return err
	}

	args := Arguments{Config: *c}

	return args.validate(false)
}

// unsupportedInFragment reports the deprecated attributes, which beyla.config
// doesn't accept. The attributes that only make sense on beyla.ebpf, and the
// deprecated top-level ones, aren't part of Config at all.
func (c *Config) unsupportedInFragment() error {
	var unsupported []string

	for _, deprecated := range []struct {
		name string
		set  bool
	}{
		{"discovery.services", len(c.Discovery.Services) > 0},
		{"discovery.exclude_services", len(c.Discovery.ExcludeServices) > 0},
		{"discovery.default_exclude_services", len(c.Discovery.DefaultExcludeServices) > 0},
		{"metrics.network.enable", c.Metrics.Network.Enable},
		{"jvm_runtime_metrics.enabled", c.JVMRuntimeMetrics.Enabled},
		{"name_resolver.ecs.refresh_interval", c.NameResolver.ECS.RefreshInterval != 0},
	} {
		if deprecated.set {
			unsupported = append(unsupported, deprecated.name)
		}
	}

	if len(unsupported) == 0 {
		return nil
	}

	return fmt.Errorf("beyla.config doesn't support the deprecated %s", strings.Join(unsupported, ", "))
}
