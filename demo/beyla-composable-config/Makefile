# Composable Beyla configuration test. See README.md.

REPO   := $(abspath ../..)
IMAGE  ?= alloy-beyla-demo:dev
ARCH   ?= $(shell docker info --format '{{.Architecture}}' | sed 's/x86_64/amd64/;s/aarch64/arm64/')
# The Docker build context. build/ is ignored by git.
CONTEXT := $(REPO)/build/alloy-beyla-demo

.PHONY: test image clean

# Builds the image, then runs the test. The test plan loads the image into the cluster.
test: image
	helm-test

# Cross-compiles Alloy on the host, because building it inside Docker needs more
# memory than Docker Desktop gives by default, and packages it in a thin image.
image:
	$(MAKE) -C $(REPO) download-beyla
	mkdir -p $(CONTEXT)
	cd $(REPO)/collector && GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0 \
	  go build -tags "gore2regex netgo" -o $(CONTEXT)/alloy .
	cp Dockerfile $(CONTEXT)/Dockerfile
	docker build --platform linux/$(ARCH) -t $(IMAGE) $(CONTEXT)

# Deletes the test cluster.
clean:
	delete-cluster
