#!/usr/bin/env bash
# The memory both backends use, measured the same way: each in its runtime image, on fresh data, at rest and after a login
# and 12 camera photos for the wall (the most work the hub does). From /proc/<pid>/status of the container's one process;
# swap counts, so a process pushed out to swap doesn't look small.
#   scripts/measure-memory.sh
# PYTHON: the Python with Pillow that makes the photos (default venv/bin/python); PYTHON_IMAGE, GO_IMAGE: images of backend/ and
# backend-go/ to use instead of building them. The Go backend runs with GOMEMLIMIT=64MiB, as compose sets it.
# The containers are in a network of their own that leads nowhere; they, it, the images built here and the photos (invented,
# 12 million pixels each) are removed at the end.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
python="$(realpath -s "${PYTHON:-$root/venv/bin/python}")"
name="hub-memory-$$"
tmp="$(mktemp -d)"
built=()
cleanup() {
    docker rm -f "$name" >/dev/null 2>&1 || true
    docker network rm "$name" >/dev/null 2>&1 || true
    if [ ${#built[@]} -gt 0 ]; then docker rmi "${built[@]}" >/dev/null 2>&1 || true; fi
    rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

if [ -z "${PYTHON_IMAGE:-}" ]; then
    PYTHON_IMAGE="family-hub-backend:$name"
    built+=("$PYTHON_IMAGE")
    docker build -q -t "$PYTHON_IMAGE" "$root/backend" >/dev/null
fi
if [ -z "${GO_IMAGE:-}" ]; then
    GO_IMAGE="family-hub-backend-go:$name"
    built+=("$GO_IMAGE")
    docker build -q -t "$GO_IMAGE" "$root/backend-go" >/dev/null
fi
docker network create --internal "$name" >/dev/null

mkdir "$tmp/photos"
"$python" - "$tmp/photos" <<'PY'
import sys
from PIL import Image

# Noise over a gradient: about as large a file and as much work as a camera's photo
for i in range(12):
    noise = Image.effect_noise((4000, 3000), 40 + i)
    picture = Image.merge("RGB", (noise, Image.linear_gradient("L").resize((4000, 3000)), noise.transpose(Image.Transpose.ROTATE_180)))
    picture.save(f"{sys.argv[1]}/{i}.jpg", quality=90)
PY

memory() {  # <when>
    awk -v when="$1" '
        /^VmHWM:/ { peak = $2 } /^VmRSS:/ { rss = $2 } /^RssAnon:/ { anon = $2 } /^VmSwap:/ { swap = $2 }
        END { printf "  %-18s %6.1f MiB in all, %6.1f MiB its own (not mapped files), %6.1f MiB at most so far\n",
              when, (rss + swap) / 1024, (anon + swap) / 1024, peak / 1024 }' "/proc/$pid/status"
}

measure() {  # <title> <image> <option>...
    local title="$1" image="$2" address ids id began
    shift 2
    mkdir "$tmp/data"
    docker run -d --name "$name" --network "$name" --user "$(id -u):$(id -g)" -v "$tmp/data:/app/data" -v "$tmp/photos:/photos:ro" \
        -e DATABASE_URL=sqlite:///./data/hub.db -e DATA_DIR=./data -e PHOTO_DIR=/photos -e INITIAL_ADMIN_PIN=8305 \
        -e TZ=Europe/Zurich "$@" "$image" >/dev/null
    address="http://$(docker inspect -f "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}" "$name"):8000"
    pid="$(docker inspect -f '{{.State.Pid}}' "$name")"
    for _ in $(seq 60); do
        if curl -fsS -o /dev/null --noproxy '*' "$address/health" 2>/dev/null; then break; fi
        sleep 0.5
    done
    echo "$title"
    sleep 10
    memory "at rest"
    curl -fsS -o /dev/null --noproxy '*' -H 'X-Requested-With: hub' -H 'Content-Type: application/json' \
        -d '{"name": "Admin", "pin": "8305"}' "$address/api/login"
    ids="$(curl -fsS --noproxy '*' "$address/api/wall/photos" | grep -oE '[0-9a-f]{16}')"
    [ "$(wc -l <<<"$ids")" = 12 ] || { echo "not 12 photos" >&2; exit 1; }
    began=$(date +%s%N)
    for id in $ids; do curl -fsS -o /dev/null --noproxy '*' "$address/api/wall/photos/$id"; done
    echo "  12 photos scaled in $(( ($(date +%s%N) - began) / 1000000 )) ms"
    memory "right after"
    sleep 30
    memory "30 s later"
    docker rm -f "$name" >/dev/null
    rm -rf "$tmp/data"
}

measure "Python" "$PYTHON_IMAGE"
measure "Go, GOMEMLIMIT=64MiB" "$GO_IMAGE" -e GOMEMLIMIT=64MiB
