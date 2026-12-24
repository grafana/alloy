package config

import (
	"fmt"
	"strings"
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
