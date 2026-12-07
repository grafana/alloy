package harness

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// containerdSnapshotterDriver is the storage driver type Docker reports when
// it uses the containerd image store.
const containerdSnapshotterDriver = "io.containerd.snapshotter.v1"

// KindLoadImage loads image from the local Docker daemon into every node of
// the kind cluster.
//
// With Docker's containerd image store, `kind load docker-image` fails with
// "content digest ... not found" for multi-platform images. `docker save`
// exports the whole image index, but the daemon only holds the blobs for the
// platform it pulled, and kind imports the archive with
// `ctr images import --all-platforms`. See
// https://github.com/kubernetes-sigs/kind/issues/3795. With that image store,
// KindLoadImage streams the archive into each node's containerd and imports
// only the node's platform. With the classic image store it uses
// `kind load docker-image`.
func KindLoadImage(cluster, image string) error {
	daemon, err := dockerDaemon()
	if err != nil {
		return err
	}
	if !daemon.containerdStore {
		return RunCommand("kind", "load", "docker-image", image, "--name", cluster)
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
		if err := importImageToNode(node, image, daemon.platform); err != nil {
			return fmt.Errorf("load %s into node %s: %w", image, node, err)
		}
	}
	return nil
}

// dockerDaemonInfo describes the local Docker daemon.
type dockerDaemonInfo struct {
	// containerdStore is true when the daemon uses the containerd image store.
	containerdStore bool
	// platform is the daemon's platform, for example linux/amd64.
	platform string
}

// dockerDaemon inspects the local Docker daemon once per process.
var dockerDaemon = sync.OnceValues(func() (dockerDaemonInfo, error) {
	drivers, err := RunCommandOutput("docker", "info", "--format", "{{json .DriverStatus}}")
	if err != nil {
		return dockerDaemonInfo{}, err
	}
	platform, err := RunCommandOutput("docker", "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
	if err != nil {
		return dockerDaemonInfo{}, err
	}
	return dockerDaemonInfo{
		containerdStore: strings.Contains(drivers, containerdSnapshotterDriver),
		platform:        strings.TrimSpace(platform),
	}, nil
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
