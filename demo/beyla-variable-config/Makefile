# Beyla configuration with variables test. See README.md.

REPO   := $(abspath ../..)
IMAGE  ?= alloy-beyla-variables:dev
ARCH   ?= $(shell docker info --format '{{.Architecture}}' | sed 's/x86_64/amd64/;s/aarch64/arm64/')
# Set UI=1 to build the Alloy UI into the image. It needs Node, and takes longer.
UI     ?= 0
# The Docker build context. build/ is ignored by git.
CONTEXT := $(REPO)/build/alloy-beyla-variables

ifeq ($(UI),1)
TAGS := gore2regex netgo embedalloyui
else
TAGS := gore2regex netgo
endif

.PHONY: test image clean

# Builds the image, then runs the test. The test plan loads the image into the cluster.
test: image
	helm-test

# Cross-compiles Alloy on the host, because building it inside Docker needs more
# memory than Docker Desktop gives by default, and packages it in a thin image.
# The image has no UI unless you set UI=1: make image UI=1
image:
	$(MAKE) -C $(REPO) download-beyla
ifeq ($(UI),1)
	$(MAKE) -C $(REPO) generate-ui USE_CONTAINER=0
endif
	mkdir -p $(CONTEXT)
	cd $(REPO)/collector && GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0 \
	  go build -tags "$(TAGS)" -o $(CONTEXT)/alloy .
	cp Dockerfile $(CONTEXT)/Dockerfile
	docker build --platform linux/$(ARCH) -t $(IMAGE) $(CONTEXT)

# Deletes the test cluster.
clean:
	delete-cluster
