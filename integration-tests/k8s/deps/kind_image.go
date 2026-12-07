package deps

import (
	"fmt"
	"os"
	"strings"

	"github.com/grafana/alloy/integration-tests/k8s/harness"
	"github.com/grafana/alloy/integration-tests/k8s/util"
)

// ensureKindImage pulls image if missing and loads it into the runner's
// kind cluster. Use it for deps pulling a pinned upstream image (e.g.
// prom/blackbox-exporter); images built from this repo are pre-loaded
// by the runner.
func ensureKindImage(image string) error {
	if image == "" {
		return fmt.Errorf("image is required")
	}
	cluster := harness.KindClusterName()
	if cluster == "" {
		return fmt.Errorf("kind cluster name not set; ensure the test runner exported ALLOY_TESTS_KIND_CLUSTER")
	}

	if err := ensureLocalImage(image); err != nil {
		return err
	}
	return util.Step(fmt.Sprintf("kind load %s", image), func() error {
		return kindLoadImage(image, cluster)
	})
}

// kindLoadImage saves only the node's platform and loads that archive.
// `kind load docker-image` imports every platform of a multi-arch image, which
// fails with Docker's containerd image store since only the pulled platform's
// layers are present locally: https://github.com/kubernetes-sigs/kind/issues/3795
func kindLoadImage(image, cluster string) error {
	// kind nodes run on the daemon's platform, which can differ from the one
	// this binary was built for.
	platform, err := harness.RunCommandOutput("docker", "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
	if err != nil {
		return err
	}

	f, err := os.CreateTemp("", "kind-image-*.tar")
	if err != nil {
		return err
	}
	f.Close()
	defer os.Remove(f.Name())

	if err := harness.RunCommand("docker", "image", "save", "--platform", strings.TrimSpace(platform), "-o", f.Name(), image); err != nil {
		return err
	}
	return harness.RunCommand("kind", "load", "image-archive", f.Name(), "--name", cluster)
}

// ensureLocalImage pulls image only if it's not already in the local daemon.
func ensureLocalImage(image string) error {
	if err := harness.RunCommandQuiet("docker", "image", "inspect", image); err == nil {
		return nil
	}
	return util.Step(fmt.Sprintf("docker pull %s", image), func() error {
		return harness.RunCommand("docker", "pull", image)
	})
}
