# Packages an Alloy binary that was cross-compiled on the host (see the Makefile).
# Building Alloy inside Docker needs more memory than Docker Desktop gives by default.
FROM docker.io/library/ubuntu:noble
RUN apt-get update \
    && apt-get install -qy --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY alloy /bin/alloy
RUN mkdir -p /var/lib/alloy/data /etc/alloy
ENTRYPOINT ["/bin/alloy"]
ENV ALLOY_DEPLOY_MODE=docker
CMD ["run", "/etc/alloy/config.alloy", "--storage.path=/var/lib/alloy/data"]
