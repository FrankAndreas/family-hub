#!/usr/bin/env bash
# The contract check of the Go backend: starts the Python backend and the Go backend (its runtime image, on the host
# network) on fresh data, runs the same API session against both and compares the answers (scripts/contract_session.py
# says how). Then it swaps the folders: each backend goes on with the other's data. Last comes a hub with little set up.
#   scripts/contract-check.sh
# PYTHON: the Python with the backend's packages (default venv/bin/python); GO_IMAGE: an image of backend-go to use
# instead of building one; KEEP: a folder to keep both backends' logs in.
#
# Nothing goes to another server: mails go to a file; Cloudflare, Open-Meteo and the planner are stand-ins on this machine,
# and a proxy here takes, notes and refuses whatever else is asked for. Everything is in a temporary folder, removed at
# the end with the container and the image: backend/data is never touched. Ports 8120 to 8124 must be free.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
python="$(realpath -s "${PYTHON:-$root/venv/bin/python}")"
py_port=8120 go_port=8121 planner_port=8122 cloudflare_port=8123 proxy_port=8124
container=hub-contract-backend-go

ports_free() {
    local port
    for port in $py_port $go_port $planner_port $cloudflare_port $proxy_port; do
        if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
            echo "port $port is taken" >&2
            exit 1
        fi
    done
}
stop() {  # a process started here, until it has ended
    [ -n "$1" ] || return 0
    kill "$1" 2>/dev/null || true
    wait "$1" 2>/dev/null || true
}
cleanup() {
    docker rm -f "$container" >/dev/null 2>&1 || true
    stop "$python_pid"; stop "$planner_pid"; stop "$fakes_pid"
    if [ -n "${KEEP:-}" ]; then mkdir -p "$KEEP" && cp "$tmp"/*.log "$KEEP" || true; fi
    rm -rf "$tmp"
    [ -n "${GO_IMAGE:-}" ] || docker rmi family-hub-backend-go:contract >/dev/null 2>&1 || true
}

# Before the build, so a second run by mistake leaves the first one's image alone, and again after it. From the build on
# the image goes by its id, which no other build can move
ports_free
if [ -z "${GO_IMAGE:-}" ]; then
    image="$(docker build -q -t family-hub-backend-go:contract "$root/backend-go")"
    ports_free
else
    image="$GO_IMAGE"
fi
# Only now: the container of a run that holds the ports is not this one's to remove
tmp="$(mktemp -d)"
python_pid="" planner_pid="" fakes_pid=""
trap cleanup EXIT
trap 'exit 130' INT TERM
docker rm -f "$container" >/dev/null 2>&1 || true
state="$tmp/state"
mkdir -p "$state" "$tmp/data-python" "$tmp/data-go" "$tmp/bare-python" "$tmp/bare-go"

answers() { curl -fsS -o /dev/null --noproxy '*' "$@" 2>/dev/null; }
wait_for() {
    local _
    for _ in $(seq 1 120); do
        if answers "$@"; then return 0; fi
        sleep 0.5
    done
    echo "no answer: $*" >&2
    tail -n 30 "$tmp"/*.log >&2 || true
    docker logs --tail 30 "$container" >&2 || true
    return 1
}

# Both backends with the same settings: start_backends <Python's data folder> <Go's> <setting>...
start_backends() {
    python_data="$1" go_data="$2"
    shift 2
    local settings=(INITIAL_ADMIN_PIN=8305 TZ=Europe/Zurich SSL_CERT_FILE="$state/ca.pem"
        HTTPS_PROXY="http://127.0.0.1:$proxy_port" HTTP_PROXY="http://127.0.0.1:$proxy_port"
        https_proxy="http://127.0.0.1:$proxy_port" http_proxy="http://127.0.0.1:$proxy_port"
        NO_PROXY=localhost,127.0.0.1 no_proxy=localhost,127.0.0.1 "$@")
    # A clean environment: no setting of this shell reaches it
    (cd "$root/backend" && exec env -i PATH="$PATH" PYTHONDONTWRITEBYTECODE=1 "${settings[@]}" \
        DATABASE_URL="sqlite:///$python_data/hub.db" DATA_DIR="$python_data" MAIL_OUTBOX="$state/outbox-python.jsonl" \
        "$python" -m uvicorn app.main:app --port "$py_port" >>"$tmp/python.log" 2>&1) &
    python_pid=$!
    local setting options=()
    for setting in "${settings[@]}"; do options+=(-e "$setting"); done
    # GOMEMLIMIT as in compose. Should anything go past the proxy, these names lead nowhere
    docker run -d --name "$container" --network host --user "$(id -u):$(id -g)" -v "$tmp:$tmp" "${options[@]}" \
        --add-host api.open-meteo.com:127.0.0.1 --add-host api.resend.com:127.0.0.1 \
        -e DATABASE_URL="sqlite:///$go_data/hub.db" -e DATA_DIR="$go_data" -e MAIL_OUTBOX="$state/outbox-go.jsonl" \
        -e GOMEMLIMIT=64MiB "$image" serve --port "$go_port" >/dev/null
    wait_for "http://127.0.0.1:$py_port/health"
    wait_for "http://127.0.0.1:$go_port/health"
}

stop_backends() {
    stop "$python_pid"
    python_pid=""
    docker stop "$container" >/dev/null
    docker logs "$container" >>"$tmp/go.log" 2>&1
    docker rm "$container" >/dev/null
}

status=0
session() {  # one mode; differences are kept for the end, anything else ends the check
    local code=0
    "$python" "$root/scripts/contract_session.py" "$1" --state "$state" \
        --python "$py_port:$python_data:$state/outbox-python.jsonl" --go "$go_port:$go_data:$state/outbox-go.jsonl" || code=$?
    case "$code" in
        0) ;;
        3) status=1 ;;
        *) tail -n 30 "$tmp"/*.log >&2; docker logs --tail 30 "$container" >&2; exit 1 ;;
    esac
}

"$python" "$root/scripts/contract_session.py" photos --state "$state"
"$python" "$root/scripts/contract_session.py" fakes --state "$state" --proxy "$proxy_port" >"$tmp/fakes.log" 2>&1 &
fakes_pid=$!
PORT=$planner_port EXTRA_EVENTS=1 TZ=Europe/Zurich node "$root/e2e/fake-planner.mjs" >"$tmp/planner.log" 2>&1 &
planner_pid=$!
wait_for --cacert "$state/ca.pem" "https://localhost:$cloudflare_port/cdn-cgi/access/certs"
wait_for "http://127.0.0.1:$planner_port/health"
rm -f "$state/outside.jsonl"

family=(COOKIE_DOMAIN=local.example.org DEFAULT_LANGUAGE=en HUB_PUBLIC_URL=https://home.local.example.org
    RESEND_API_KEY=test MAIL_FROM=hub@example.org CF_TEAM_DOMAIN="localhost:$cloudflare_port"
    CF_AUDIENCE="$(printf 'a%.0s' {1..64}), $(printf 'b%.0s' {1..64})" PLANNER_URL="http://127.0.0.1:$planner_port/"
    PHOTO_DIR="$state/photos" WALL_HOSTS=home.local.example.org)

echo "== The same session against both"
start_backends "$tmp/data-python" "$tmp/data-go" "${family[@]}"
session session
stop_backends

echo "== Swapped: each goes on with the other's data"
start_backends "$tmp/data-go" "$tmp/data-python" "${family[@]}"
session swapped
stop_backends

echo "== A hub with little set up, then with a broken database"
start_backends "$tmp/bare-python" "$tmp/bare-go" COOKIE_INSECURE=1 PLANNER_URL=http://127.0.0.1:1
session bare
stop_backends

echo "== What went out, and the logs"
if grep -v '"host": "localhost:8123"' "$state/outside.jsonl" | grep -vE '"(connect|host)": "api.open-meteo.com'; then
    echo "a backend asked for another server (see above); the proxy refused it" >&2
    status=1
fi
"$python" - "$state/secrets.json" "$tmp/python.log" "$tmp/go.log" <<'PY' || status=1
import json, re, sys

secrets, found = json.load(open(sys.argv[1])), 0
for path in sys.argv[2:]:
    lines = [line for line in open(path) if "INITIAL PIN" not in line]
    for line in lines:
        if any(len(s) > 12 and s in line for s in secrets) or re.search(r"[\w.]+@example|(?<![\d.:])(8305|2746|9152|6093)(?!\d)", line, re.I):
            # Python's access log is uvicorn's, with paths only
            print(f"A SECRET IN {path.split('/')[-1]}: {line.rstrip()[:200]}")
            found += 1
    print(f"{path.split('/')[-1]}: {len(lines)} lines, no PIN, token, link or address" if not found else f"{found} line(s) with a secret")
sys.exit(bool(found))
PY
echo "The Go backend's warnings and errors (each once):"
grep -E ' (WARN|ERROR) |level=(WARN|ERROR)' "$tmp/go.log" | sed -E 's/^[0-9/ T:.+-]+//; s/^time=[^ ]+ //' | sort | uniq -c | sed 's/^/  /' | cut -c1-220

if [ "$status" = 0 ]; then echo "contract ok"; else echo "contract check failed" >&2; fi
exit "$status"
