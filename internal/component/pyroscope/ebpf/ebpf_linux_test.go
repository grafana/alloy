//go:build (linux && arm64) || (linux && amd64)

package ebpf

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/component/pyroscope"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
)

func TestUnmarshalConfig(t *testing.T) {
	for _, tt := range []struct {
		name        string
		in          string
		expected    func() Arguments
		expectedErr string
	}{
		{
			name: "required-params-only",
			in: `
targets = [{"service_name" = "foo", "container_id"= "cid"}]
forward_to = []
`,
			expected: func() Arguments {
				x := NewDefaultArguments()
				x.Targets = []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"container_id": "cid",
						"service_name": "foo",
					}),
				}
				x.ForwardTo = []pyroscope.Appendable{}
				return x
			},
		},
		{
			name: "full-config",
			in: `
targets = [{"service_name" = "foo", "container_id"= "cid"}]
forward_to = []
collect_interval = "3s"
reporter_jitter = 0.2
sample_rate = 239
bpf_fs_root = "/sys/fs/bpf/custom"
obi_process_context_enabled = true

probe_links = ["uprobe:/bin/bash:main"]
`,
			expected: func() Arguments {
				x := NewDefaultArguments()
				x.Targets = []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"container_id": "cid",
						"service_name": "foo",
					}),
				}
				x.ForwardTo = []pyroscope.Appendable{}
				x.ReporterJitter = 0.2
				x.CollectInterval = time.Second * 3
				x.SampleRate = 239
				x.BPFFSRoot = "/sys/fs/bpf/custom"
				x.OBIProcessContextEnabled = true
				x.ProbeLinks = []string{"uprobe:/bin/bash:main"}
				return x
			},
		},
		{
			name: "deprecated-u-probe-links-alias",
			in: `
targets = [{"service_name" = "foo", "container_id"= "cid"}]
forward_to = []
u_probe_links = ["/bin/sh:entry"]
`,
			expected: func() Arguments {
				x := NewDefaultArguments()
				x.Targets = []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"container_id": "cid",
						"service_name": "foo",
					}),
				}
				x.ForwardTo = []pyroscope.Appendable{}
				x.DeprecatedArguments.UProbeLinks = []string{"/bin/sh:entry"}
				return x
			},
		},
		{
			name: "with-off-cpu-threshold",
			in: `
	targets = [{"service_name" = "foo", "container_id"= "cid"}]
	forward_to = []
	off_cpu_threshold = 1
	`,
			expected: func() Arguments {
				x := NewDefaultArguments()
				x.Targets = []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"container_id": "cid",
						"service_name": "foo",
					}),
				}
				x.ForwardTo = []pyroscope.Appendable{}
				x.OffCPUThreshold = 1
				return x
			},
		},
		{
			name: "with-no-kernel-version-check",
			in: `
	targets = [{"service_name" = "foo", "container_id"= "cid"}]
	forward_to = []
	no_kernel_version_check = true
	`,
			expected: func() Arguments {
				x := NewDefaultArguments()
				x.Targets = []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"container_id": "cid",
						"service_name": "foo",
					}),
				}
				x.ForwardTo = []pyroscope.Appendable{}
				x.NoKernelVersionCheck = true
				return x
			},
		},
		{
			name: "syntax-problem",
			in: `
targets = [{"service_name" = "foo", "container_id"= "cid"}]
forward_to = []
collect_interval = 3s"
`,
			expectedErr: "4:21: expected TERMINATOR, got IDENT (and 1 more diagnostics)",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			arg := Arguments{}
			if tt.expectedErr != "" {
				err := syntax.Unmarshal([]byte(tt.in), &arg)
				require.Error(t, err)
				require.Equal(t, tt.expectedErr, err.Error())
				return
			}
			require.NoError(t, syntax.Unmarshal([]byte(tt.in), &arg))
			require.Equal(t, tt.expected(), arg)
		})
	}
}

func TestRejectDebugInfoConfig(t *testing.T) {
	var args Arguments
	err := syntax.Unmarshal([]byte(`
forward_to = []
debug_info {
	upload = true
}
`), &args)
	require.ErrorContains(t, err, `unrecognized block name "debug_info"`)
}

func TestConvertNoKernelVersionCheck(t *testing.T) {
	args := NewDefaultArguments()
	cfg, err := args.Convert()
	require.NoError(t, err)
	require.False(t, cfg.NoKernelVersionCheck)

	args.NoKernelVersionCheck = true
	cfg, err = args.Convert()
	require.NoError(t, err)
	require.True(t, cfg.NoKernelVersionCheck)
}

func TestValidateReporterJitter(t *testing.T) {
	for _, tt := range []struct {
		name        string
		jitter      float64
		expectedErr string
	}{
		{name: "zero is the default", jitter: 0},
		{name: "fraction within range", jitter: 0.5},
		{name: "upper bound", jitter: 1},
		{
			name:        "negative",
			jitter:      -0.1,
			expectedErr: "reporter_jitter must be within [0, 1], got -0.1",
		},
		{
			name:        "above one",
			jitter:      1.5,
			expectedErr: "reporter_jitter must be within [0, 1], got 1.5",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := Arguments{ReporterJitter: tt.jitter}
			err := args.Validate()
			if tt.expectedErr != "" {
				require.EqualError(t, err, tt.expectedErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestConvertReporterJitter(t *testing.T) {
	args := NewDefaultArguments()
	require.Equal(t, 0.0, args.ReporterJitter)
	cfg, err := args.Convert()
	require.NoError(t, err)
	require.Equal(t, 0.0, cfg.ReporterJitter)

	args.ReporterJitter = 0.3
	cfg, err = args.Convert()
	require.NoError(t, err)
	require.Equal(t, 0.3, cfg.ReporterJitter)
}

func TestProbeLinks(t *testing.T) {
	t.Run("new probe links", func(t *testing.T) {
		args := NewDefaultArguments()
		args.ProbeLinks = []string{"kprobe:do_sys_open"}
		args.DeprecatedArguments.UProbeLinks = []string{"/bin/sh:entry"}
		require.Equal(t, []string{"kprobe:do_sys_open"}, args.probeLinks())
	})

	t.Run("deprecated uprobe links", func(t *testing.T) {
		args := NewDefaultArguments()
		args.DeprecatedArguments.UProbeLinks = []string{"/bin/sh:entry"}
		require.Equal(t, []string{"uprobe:/bin/sh:entry"}, args.probeLinks())
	})
}

func TestProbes(t *testing.T) {
	args := NewDefaultArguments()
	probes, err := args.probes(t.Context())
	require.NoError(t, err)
	require.Empty(t, probes)

	args.OffCPUThreshold = 0.5
	args.ProbeLinks = []string{"kprobe:do_sys_open", "uprobe:/bin/sh:main"}
	probes, err = args.probes(t.Context())
	require.NoError(t, err)
	require.Len(t, probes, 3)

	args.ProbeLinks = []string{"uprobe:/bin/sh"}
	_, err = args.probes(t.Context())
	require.Error(t, err)
}

func TestReconstructionAfterError(t *testing.T) {
	// The goal here is to produce an error when trying to create the symbol cache directory.
	// To keep things simple, we create a file and attempt to use it as a directory.
	f, err := os.CreateTemp(t.TempDir(), "")
	defer os.RemoveAll(f.Name())
	require.NoError(t, err)
	invalidCachePath := filepath.Join(f.Name(), "symb.cache")

	logger := util.TestAlloyLogger(t).Slog()
	reg := prometheus.NewRegistry()

	args := NewDefaultArguments()
	args.SymbCachePath = invalidCachePath
	_, err = New(logger, reg, "test-ebpf", args)
	require.Error(t, err)

	args = NewDefaultArguments()
	_, err = New(logger, reg, "test-ebpf", args)
	require.NoError(t, err)
}
