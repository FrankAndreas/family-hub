#!/usr/bin/env bash
# Runs a command in the Go dev container, in go/ or the folder GO_DIR names (nothing is installed on the host).
#   scripts/go-dev.sh go test ./...
#   GO_DIR=backend scripts/go-dev.sh go test ./...
#   GO_DIR=backend scripts/go-dev.sh sqlc generate
# The image is built from go/dev.Dockerfile on first use (Docker's cache makes later builds instant);
# the Go module and build caches live in a named volume. The command runs as the host user, so files it
# writes in the repo are yours. GO_DEV_ARGS: more options for docker run (scripts/dev-backend.sh).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image=family-hub-go-dev
dir="${GO_DIR:-go}"
# Docker would make a folder that isn't there, as root
[ -d "$root/$dir" ] || { echo "GO_DIR: no folder $dir in $root" >&2; exit 1; }

docker build -q -t "$image" -f "$root/go/dev.Dockerfile" "$root/go" >/dev/null

tty=()
if [ -t 0 ] && [ -t 1 ]; then tty=(-t); fi

exec docker run --rm -i "${tty[@]}" \
    --user "$(id -u):$(id -g)" \
    -v "$root":/src \
    -v family-hub-go-cache:/go-cache \
    -w "/src/$dir" \
    -e HOME=/go-cache/home \
    -e GOMODCACHE=/go-cache/mod \
    -e GOCACHE=/go-cache/build \
    -e GOPATH=/go-cache/gopath \
    -e GOFLAGS=-buildvcs=false \
    ${GO_DEV_ARGS:-} \
    "$image" "$@"
