package deps

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/grafana/alloy/integration-tests/k8s/harness"
	"github.com/grafana/alloy/integration-tests/k8s/util"
)

// manifestImageRe matches the image of a container in a k8s manifest.
var manifestImageRe = regexp.MustCompile(`(?m)^\s*(?:-\s+)?image:\s*["']?([^"'\s#]+)`)

// manifestImages returns the distinct container images in manifest, in order.
func manifestImages(manifest string) []string {
	var images []string
	for _, m := range manifestImageRe.FindAllStringSubmatch(manifest, -1) {
		if !slices.Contains(images, m[1]) {
			images = append(images, m[1])
		}
	}
	return images
}

// ensureKindImages loads every image in manifest into the runner's kind
// cluster, so the manifest is the only place an image is pinned.
func ensureKindImages(manifest string) error {
	images := manifestImages(manifest)
	if len(images) == 0 {
		return fmt.Errorf("manifest has no images")
	}
	for _, image := range images {
		if err := ensureKindImage(image); err != nil {
			return err
		}
	}
	return nil
}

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
		return harness.KindLoadImage(cluster, image)
	})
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
