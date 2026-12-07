package variable_test

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component"
	_ "github.com/grafana/alloy/internal/component/beyla/ebpf" // Register beyla.config.
	"github.com/grafana/alloy/internal/component/variable"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/runtime"
	"github.com/grafana/alloy/internal/runtime/logging"
)

func newController(t *testing.T) *runtime.Runtime {
	t.Helper()

	logger, err := logging.New(io.Discard, logging.DefaultOptions)
	require.NoError(t, err)

	ctrl, err := runtime.New(runtime.Options{
		Logger:       logger,
		DataPath:     t.TempDir(),
		MinStability: featuregate.StabilityExperimental,
	})
	require.NoError(t, err)

	return ctrl
}

// load starts a controller that runs config and loads other configs into it.
func load(t *testing.T, config string) (ctrl *runtime.Runtime, reload func(config string)) {
	t.Helper()

	ctrl = newController(t)

	reload = func(config string) {
		t.Helper()

		source, err := runtime.ParseSource(t.Name(), []byte(config))
		require.NoError(t, err)
		require.NoError(t, ctrl.LoadSource(source, nil, ""))
	}
	reload(config)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		ctrl.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	require.Eventually(t, ctrl.LoadComplete, 3*time.Second, 10*time.Millisecond)

	return ctrl, reload
}

func exportsOf(t *testing.T, ctrl *runtime.Runtime, id string) variable.Exports {
	t.Helper()

	info, err := ctrl.GetComponent(component.ID{LocalID: id}, component.InfoOptions{GetHealth: true, GetExports: true})
	require.NoError(t, err)

	exports, _ := info.Exports.(variable.Exports)

	return exports
}

func TestPipeline_ListAcrossComponents(t *testing.T) {
	ctrl, reload := load(t, `
		variable.list "list" {
			type = "string"
		}

		variable.append "second" {
			variable = variable.list.list
			value    = "second"
		}

		variable.append "first" {
			variable = variable.list.list
			value    = "first"
			order    = -1
		}

		// A consumer: it follows the list.
		variable.alias "consumer" {
			value = variable.list.list.value
		}
	`)

	consumed := func() any {
		exports := exportsOf(t, ctrl, "variable.alias.consumer")
		return exports.Value
	}

	require.Eventually(t, func() bool {
		return len(toSlice(consumed())) == 2
	}, 3*time.Second, 10*time.Millisecond)
	require.Equal(t, []any{"first", "second"}, toSlice(consumed()))

	// Dropping a contributor from the config, like disabling its pipeline,
	// takes its value out of the list.
	reload(`
		variable.list "list" {
			type = "string"
		}

		variable.append "first" {
			variable = variable.list.list
			value    = "first"
			order    = -1
		}

		variable.alias "consumer" {
			value = variable.list.list.value
		}
	`)

	require.Eventually(t, func() bool {
		return len(toSlice(consumed())) == 1
	}, 3*time.Second, 10*time.Millisecond)
	require.Equal(t, []any{"first"}, toSlice(consumed()))
}

// TestPipeline_BeylaConfigs checks that the value of a list can be passed to
// the configs argument of beyla.ebpf: the values keep their type on the way.
func TestPipeline_BeylaConfigs(t *testing.T) {
	ctrl, _ := load(t, `
		variable.list "beyla_configs" {
			type = "capsule"
		}

		beyla.config "payments" {
			log_level = "debug"
			discovery {
				instrument {
					name       = "payments"
					open_ports = "8080"
				}
			}
		}

		variable.append "payments" {
			variable = variable.list.beyla_configs
			value    = beyla.config.payments.config
		}

		beyla.config "checkout" {
			discovery {
				instrument {
					name       = "checkout"
					open_ports = "9090"
				}
			}
		}

		variable.append "checkout" {
			variable = variable.list.beyla_configs
			value    = beyla.config.checkout.config
		}
	`)

	require.Eventually(t, func() bool {
		return len(toSlice(exportsOf(t, ctrl, "variable.list.beyla_configs").Value)) == 2
	}, 3*time.Second, 10*time.Millisecond)

	// The values are still the capsules that beyla.config exports, in the order
	// of the components that appended them.
	values := toSlice(exportsOf(t, ctrl, "variable.list.beyla_configs").Value)
	require.Equal(t, "config.Fragment", fmt.Sprintf("%T", values[0]))
	require.Equal(t, "config.Fragment", fmt.Sprintf("%T", values[1]))
}

// TestPipeline_AcrossModules declares a variable in one module and exports it,
// then passes it to other modules that append to it, like pipelines of Fleet
// Management that can't reference each other.
func TestPipeline_AcrossModules(t *testing.T) {
	const modules = `
		declare "registry" {
			variable.list "configs" {
				type = "string"
			}

			export "configs" {
				value = variable.list.configs
			}
		}

		declare "contributor" {
			argument "configs" {}
			argument "name" {}

			variable.append "item" {
				variable = argument.configs.value
				value    = argument.name.value
			}
		}

		declare "consumer" {
			argument "configs" {}

			export "seen" {
				value = argument.configs.value.value
			}
		}
`

	ctrl, reload := load(t, modules+`
		registry "main" {}

		contributor "a" {
			configs = registry.main.configs
			name    = "a"
		}

		contributor "b" {
			configs = registry.main.configs
			name    = "b"
		}

		consumer "main" {
			configs = registry.main.configs
		}

		variable.alias "root_consumer" {
			value = registry.main.configs.value
		}
	`)

	seen := func() []any {
		info, err := ctrl.GetComponent(component.ID{LocalID: "variable.alias.root_consumer"}, component.InfoOptions{GetExports: true})
		require.NoError(t, err)
		return toSlice(info.Exports.(variable.Exports).Value)
	}

	require.Eventually(t, func() bool { return len(seen()) == 2 }, 3*time.Second, 10*time.Millisecond)
	require.Equal(t, []any{"a", "b"}, seen())

	// The debug info names the components in the other modules.
	info, err := ctrl.GetComponent(component.ID{ModuleID: "registry.main", LocalID: "variable.list.configs"},
		component.InfoOptions{GetDebugInfo: true})
	require.NoError(t, err)
	var components []string
	for _, c := range info.DebugInfo.(variable.DebugInfo).Contributions {
		components = append(components, c.Component)
	}
	require.Equal(t, []string{"contributor.a/variable.append.item", "contributor.b/variable.append.item"}, components)

	// Removing a contributor, like disabling its pipeline, takes its value back.
	reload(modules + `
		registry "main" {}

		contributor "a" {
			configs = registry.main.configs
			name    = "a"
		}

		variable.alias "root_consumer" {
			value = registry.main.configs.value
		}
	`)

	require.Eventually(t, func() bool { return len(seen()) == 1 }, 3*time.Second, 10*time.Millisecond)
	require.Equal(t, []any{"a"}, seen())
}

func TestPipeline_Errors(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		wantErr string
	}{
		{
			name: "setting a const variable",
			config: `
				variable.alias "destination" {
					const = true
					value = "initial"
				}
				variable.set "overwrite" {
					variable = variable.alias.destination
					value    = "other"
				}`,
			wantErr: "variable.set.overwrite can't contribute to variable.alias.destination: the variable is const",
		},
		{
			name: "appending to a const list",
			config: `
				variable.list "configs" {
					const = true
				}
				variable.append "more" {
					variable = variable.list.configs
					value    = 1
				}`,
			wantErr: "variable.append.more can't contribute to variable.list.configs: the variable is const",
		},
		{
			name: "a value of the wrong type",
			config: `
				variable.list "numbers" {
					type = "number"
				}
				variable.append "wrong_type" {
					variable = variable.list.numbers
					value    = "not a number"
				}`,
			wantErr: "variable.append.wrong_type can't contribute to variable.list.numbers: expected a value of type number, got string",
		},
		{
			name: "the wrong kind of variable",
			config: `
				variable.list "numbers" {}
				variable.set "wrong_kind" {
					variable = variable.list.numbers
					value    = 1
				}`,
			wantErr: "variable.set.wrong_kind can't contribute to variable.list.numbers: it is a variable.list, use variable.append",
		},
		{
			name:    "an unknown type",
			config:  `variable.list "numbers" { type = "integer" }`,
			wantErr: `unknown type "integer"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := newController(t)

			source, err := runtime.ParseSource(t.Name(), []byte(tt.config))
			require.NoError(t, err)

			err = ctrl.LoadSource(source, nil, "")
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestPipeline_ConstKeepsItsValue(t *testing.T) {
	ctrl, _ := load(t, `
		variable.alias "destination" {
			const = true
			value = "initial"
		}
	`)

	exports := exportsOf(t, ctrl, "variable.alias.destination")
	require.Equal(t, "initial", exports.Value)
}

func toSlice(v any) []any {
	s, _ := v.([]any)
	return s
}
