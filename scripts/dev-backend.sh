#!/usr/bin/env bash
# Start the backend locally on port 8000 (Vite forwards /api there), with its database in backend/data. Runs in the Go
# dev container (scripts/go-dev.sh) on the host network; restart it after a change.
set -euo pipefail
export INITIAL_ADMIN_PIN="${INITIAL_ADMIN_PIN:-1111}"
# Plain http on this machine: a Secure cookie would never come back
export COOKIE_INSECURE="${COOKIE_INSECURE:-1}"
GO_DIR=backend GO_DEV_ARGS="--network host --init -e INITIAL_ADMIN_PIN -e COOKIE_INSECURE -e DEFAULT_LANGUAGE -e PLANNER_URL -e PHOTO_DIR" \
    exec "$(dirname "$0")/go-dev.sh" go run ./cmd/hub serve "$@"
