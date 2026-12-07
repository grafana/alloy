package harness

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// KindLoadImage loads image from the local Docker daemon into every node of
// the kind cluster, importing only the content for the daemon's platform.
//
// It replaces `kind load docker-image`, which fails with Docker's containerd
// image store: `docker save` exports the whole multi-platform image index,
// but the daemon only holds the blobs for the platform it pulled, and kind
// imports the archive with `ctr images import --all-platforms`, which
// requires every blob. See
// https://github.com/kubernetes-sigs/kind/issues/3795. Images from the
// classic image store hold a single platform, so importing that platform
// works the same with either store.
func KindLoadImage(cluster, image string) error {
	platform, err := dockerPlatform()
	if err != nil {
		return err
	}

	out, err := RunCommandOutput("kind", "get", "nodes", "--name", cluster)
	if err != nil {
		return err
	}
	nodes := strings.Fields(out)
	if len(nodes) == 0 {
		return fmt.Errorf("kind cluster %q has no nodes", cluster)
	}
	for _, node := range nodes {
		if err := importImageToNode(node, image, platform); err != nil {
			return fmt.Errorf("load %s into node %s: %w", image, node, err)
		}
	}
	return nil
}

// dockerPlatform returns the local Docker daemon's platform, for example
// linux/amd64. kind nodes run on that daemon, so it's also the nodes'
// platform. The result is computed once per process.
var dockerPlatform = sync.OnceValues(func() (string, error) {
	platform, err := RunCommandOutput("docker", "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
	return strings.TrimSpace(platform), err
})

// importImageToNode pipes `docker image save` into the node's containerd,
// importing only the content for platform.
func importImageToNode(node, image, platform string) error {
	save := exec.Command("docker", "image", "save", image)
	save.Env = CommandEnv()
	save.Stderr = os.Stderr
	archive, err := save.StdoutPipe()
	if err != nil {
		return err
	}

	load := exec.Command("docker", "exec", "-i", node,
		"ctr", "--namespace=k8s.io", "images", "import", "--platform", platform, "-")
	load.Env = CommandEnv()
	load.Stdin = archive
	load.Stdout = os.Stdout
	load.Stderr = os.Stderr

	if err := save.Start(); err != nil {
		return err
	}
	loadErr := load.Run()
	if loadErr != nil {
		// Stop the save if the import gave up before reading the whole
		// archive, so Wait doesn't block on a full pipe.
		_ = save.Process.Kill()
	}
	saveErr := save.Wait()
	if loadErr != nil {
		return fmt.Errorf("ctr images import: %w", loadErr)
	}
	if saveErr != nil {
		return fmt.Errorf("docker image save: %w", saveErr)
	}
	return nil
}
