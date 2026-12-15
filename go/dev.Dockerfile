# Development image for the Go module: Go toolchain and libvips headers (the pictures package needs them).
# Built by scripts/go-dev.sh and by CI, so tests run in the same environment everywhere.
FROM golang:1.27.5-trixie

RUN apt-get update \
    && apt-get install -y --no-install-recommends libvips-dev \
    && rm -rf /var/lib/apt/lists/*

# Cache folder for the named volume scripts/go-dev.sh mounts; writable for whichever user the container runs as
# (a new volume takes over this folder's permissions)
RUN mkdir -m 1777 /go-cache
