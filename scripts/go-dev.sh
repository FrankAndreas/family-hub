#!/usr/bin/env bash
# Runs a command in the Go dev container, in go/ (nothing is installed on the host).
#   scripts/go-dev.sh go test ./...
#   scripts/go-dev.sh go vet ./...
# The image is built from go/dev.Dockerfile on first use (Docker's cache makes later builds instant);
# the Go module and build caches live in a named volume. The command runs as the host user, so files it
# writes in the repo are yours.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image=family-hub-go-dev

docker build -q -t "$image" -f "$root/go/dev.Dockerfile" "$root/go" >/dev/null

tty=()
if [ -t 0 ] && [ -t 1 ]; then tty=(-t); fi

exec docker run --rm -i "${tty[@]}" \
    --user "$(id -u):$(id -g)" \
    -v "$root":/src \
    -v family-hub-go-cache:/go-cache \
    -w /src/go \
    -e HOME=/go-cache/home \
    -e GOMODCACHE=/go-cache/mod \
    -e GOCACHE=/go-cache/build \
    -e GOFLAGS=-buildvcs=false \
    ${GO_DEV_ARGS:-} \
    "$image" "$@"
