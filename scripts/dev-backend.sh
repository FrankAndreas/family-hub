#!/usr/bin/env bash
# Start the backend locally on port 8000 (Vite forwards /api there), with its database in backend/data. Runs in the Go
# dev container (scripts/go-dev.sh) on the host network; restart it after a change. PHOTO_DIR (the wall's photos): a
# folder on this machine, mounted read-only at the same path.
set -euo pipefail
export INITIAL_ADMIN_PIN="${INITIAL_ADMIN_PIN:-1111}"
# Plain http on this machine: a Secure cookie would never come back
export COOKIE_INSECURE="${COOKIE_INSECURE:-1}"
args="--network host --init -e INITIAL_ADMIN_PIN -e COOKIE_INSECURE -e DEFAULT_LANGUAGE -e PLANNER_URL -e CHORES_URL -e MEALS_URL -e WALL_KEY"
if [ -n "${PHOTO_DIR:-}" ]; then
    [ -d "$PHOTO_DIR" ] || { echo "PHOTO_DIR: no folder $PHOTO_DIR" >&2; exit 1; }
    PHOTO_DIR="$(cd "$PHOTO_DIR" && pwd)"
    # GO_DEV_ARGS is split on spaces
    case "$PHOTO_DIR" in *[[:space:]]*) echo "PHOTO_DIR: a path without spaces, please" >&2; exit 1 ;; esac
    export PHOTO_DIR
    args+=" -e PHOTO_DIR -v $PHOTO_DIR:$PHOTO_DIR:ro"
fi
GO_DIR=backend GO_DEV_ARGS="$args" exec "$(dirname "$0")/go-dev.sh" go run ./cmd/hub serve "$@"
