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
//
// A reference pinned to a digest, such as busybox:1.36@sha256:..., must also
// have a tag. `docker image save` drops the registry digest, so the image is
// saved by its tag and the digest reference is then added on each node.
// Without it, a pod using the pinned reference with imagePullPolicy: Never
// would not find the image.
func KindLoadImage(cluster, image string) error {
	platform, err := dockerPlatform()
	if err != nil {
		return err
	}

	tagged, pinned, err := splitPinnedImage(image)
	if err != nil {
		return err
	}
	if pinned != "" {
		if err := RunCommand("docker", "tag", image, tagged); err != nil {
			return err
		}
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
		if err := importImageToNode(node, tagged, platform); err != nil {
			return fmt.Errorf("load %s into node %s: %w", image, node, err)
		}
		if pinned == "" {
			continue
		}
		if err := RunCommand("docker", "exec", node,
			"ctr", "--namespace=k8s.io", "images", "tag", "--force", tagged, pinned,
		); err != nil {
			return fmt.Errorf("tag %s in node %s: %w", pinned, node, err)
		}
	}
	return nil
}

// splitPinnedImage returns image without its digest and, if image is pinned
// to a digest, the reference containerd stores for it. Both are fully
// qualified, as containerd names images, for example
// docker.io/library/busybox:1.36 and docker.io/library/busybox@sha256:....
// An image that is not pinned is returned unchanged with an empty pinned.
func splitPinnedImage(image string) (tagged, pinned string, err error) {
	name, digest, ok := strings.Cut(image, "@")
	if !ok {
		return image, "", nil
	}
	// The tag follows the last colon, unless that colon is part of a
	// registry host:port, before the last slash.
	i := strings.LastIndex(name, ":")
	if i < 0 || i < strings.LastIndex(name, "/") || i == len(name)-1 {
		return "", "", fmt.Errorf("pinned image %q needs a tag", image)
	}
	repo, tag := name[:i], name[i+1:]
	repo = qualifyImageName(repo)
	return repo + ":" + tag, repo + "@" + digest, nil
}

// qualifyImageName adds the Docker Hub registry, and the library namespace
// for official images, the way Docker and containerd do.
func qualifyImageName(repo string) string {
	first, _, hasSlash := strings.Cut(repo, "/")
	switch {
	case !hasSlash:
		return "docker.io/library/" + repo
	case strings.ContainsAny(first, ".:") || first == "localhost":
		return repo
	default:
		return "docker.io/" + repo
	}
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
