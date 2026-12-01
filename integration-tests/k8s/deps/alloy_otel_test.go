package deps

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func TestAlloyOtelManifest_HostLogMount(t *testing.T) {
	for _, mount := range []bool{false, true} {
		a := NewAlloyOtel(AlloyOtelOptions{HostLogMount: mount})
		manifest, err := a.renderManifest("alloy:test")
		require.NoError(t, err)

		var deployment struct {
			Spec struct {
				Template struct {
					Spec struct {
						Containers []struct {
							VolumeMounts []map[string]any `yaml:"volumeMounts"`
						}
						Volumes []map[string]any
					}
				}
			}
		}
		// The Deployment is the first document.
		require.NoError(t, yaml.Unmarshal([]byte(strings.Split(manifest, "\n---\n")[0]), &deployment))
		pod := deployment.Spec.Template.Spec

		if !mount {
			require.Len(t, pod.Containers[0].VolumeMounts, 1)
			require.Len(t, pod.Volumes, 1)
			continue
		}
		require.Equal(t, map[string]any{"name": "varlog", "mountPath": "/var/log", "readOnly": true}, pod.Containers[0].VolumeMounts[1])
		require.Equal(t, map[string]any{"name": "varlog", "hostPath": map[string]any{"path": "/var/log"}}, pod.Volumes[1])
	}
}
