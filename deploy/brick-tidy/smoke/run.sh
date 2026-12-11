#!/usr/bin/env bash
# Smoke test of Brick Tidy's gate (deploy/brick-tidy/Caddyfile): starts it with a fake hub and an echo server in place
# of Brick Tidy, checks what reaches Brick Tidy, and removes everything again. Needs Docker, curl and python3.
# Usage: deploy/brick-tidy/smoke/run.sh   (from any folder; SMOKE_PORT=18088 by default)
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export SMOKE_PORT="${SMOKE_PORT:-18088}"
base="http://127.0.0.1:${SMOKE_PORT}"
compose=(docker compose -p "bricks-smoke-$$" -f "$here/compose.smoke.yaml")

# Without it Docker would make an empty folder of that name for the mount
[ -f "$here/../Caddyfile" ] || { echo "FAIL  no Caddyfile in $(dirname "$here")"; exit 1; }

cleanup() { "${compose[@]}" down -v --remove-orphans >/dev/null 2>&1 || true; }
trap cleanup EXIT

failed=0
pass() { echo "PASS  $1"; }
fail() { echo "FAIL  $1"; failed=1; }

# How often the echo server (Brick Tidy's stand-in) saw a path
echo_hits() { "${compose[@]}" logs --no-log-prefix brick-tidy 2>/dev/null | grep -cF "ECHO GET $1" || true; }
# How often it saw exactly this path (for "/", which every path starts with)
echo_exact() { "${compose[@]}" logs --no-log-prefix brick-tidy 2>/dev/null | grep -cxF "ECHO GET $1" || true; }

# The X-Hub-* headers the echo server got, from its JSON answer, as sorted "name=value" lines
hub_headers() {
    python3 -c '
import json, sys
for line in sorted(f"{n.lower()}={v}" for n, v in json.load(sys.stdin)["headers"] if n.lower().startswith("x-hub-")):
    print(line)
'
}

"${compose[@]}" up -d --quiet-pull >/dev/null
# Ready once the echo server answers a static path and the fake hub refuses a request without the cookie
for _ in $(seq 1 100); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' "$base/style.css")" = 200 ] \
        && [ "$(curl -s -o /dev/null -w '%{http_code}' "$base/api/ready")" = 401 ] && break
    sleep 0.2
done

# 1. With a login: Brick Tidy gets the hub's theme, never the client's, and no other X-Hub-* header
out="$(curl -s -H 'Cookie: hub_session=ok' -H 'X-Hub-Theme: evil' -H 'X-Hub-User: person-99@evil' "$base/api/viewer")"
got="$(printf '%s' "$out" | hub_headers || true)"
if [ "$got" = "x-hub-theme=pastel" ]; then
    pass "with the cookie, upstream saw only the hub's theme (client X-Hub-Theme is replaced)"
else
    fail "with the cookie, upstream saw: ${got:-<no X-Hub-* headers>} (answer: $out)"
fi

# 2. Without a login: a page load goes to the hub, data gets the hub's 401, Brick Tidy never sees either
loc="$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "$base/")"
if [ "$loc" = "302 https://home.local.example.ch/?next=x" ] && [ "$(echo_exact /)" = 0 ]; then
    pass "page load without the cookie: 302 to the hub"
else
    fail "page load without the cookie: $loc"
fi
for path in /api/projects /media/photos/1/x.jpg /media/crops/1/x.jpg /index.html; do
    out="$(curl -s -w ' %{http_code}' -H 'X-Hub-Theme: evil' "$base$path")"
    status="${out##* }" body="${out% *}"
    if [ "$status" = 401 ] && [ "$body" = nope ] && [ "$(echo_hits "$path")" = 0 ]; then
        pass "$path without the cookie: 401 nope, upstream never reached"
    else
        fail "$path without the cookie: $status '$body', upstream hits $(echo_hits "$path")"
    fi
done

# 2b. With a login the page itself reaches Brick Tidy (and the count above can see it)
status="$(curl -s -o /dev/null -w '%{http_code}' -H 'Cookie: hub_session=ok' "$base/")"
if [ "$status" = 200 ] && [ "$(echo_exact /)" = 1 ]; then
    pass "page load with the cookie: 200, upstream reached once"
else
    fail "page load with the cookie: $status, upstream hits $(echo_exact /)"
fi

# 3. A person without access: the hub's 403
status="$(curl -s -o /dev/null -w '%{http_code}' -H 'Cookie: hub_session=other' "$base/api/no-access")"
if [ "$status" = 403 ] && [ "$(echo_hits /api/no-access)" = 0 ]; then
    pass "no access: 403, upstream never reached"
else
    fail "no access: $status, upstream hits $(echo_hits /api/no-access)"
fi

# 4. The app's own files: no login needed, and no X-Hub-* header even if the client sends one
for path in /app.js /style.css /sw.js /manifest.webmanifest /icon.svg /icon-192.png /apple-touch-icon.png \
    /theme/theme.css /theme/theme-init.js /theme/fonts/nunito-latin.woff2; do
    out="$(curl -s -w '\n%{http_code}' -H 'X-Hub-Theme: evil' "$base$path")"
    status="${out##*$'\n'}" got="$(printf '%s' "${out%$'\n'*}" | hub_headers || true)"
    if [ "$status" = 200 ] && [ -z "$got" ]; then
        pass "static $path without the cookie reaches upstream, without X-Hub-* headers"
    else
        fail "static $path: $status, X-Hub-* upstream: ${got:-none}"
    fi
done

# 5. A static prefix doesn't open other paths
for path in /theme/../api/smoke-dots /theme/%2e%2e/api/smoke-encoded /theme/../media/photos/smoke.jpg; do
    status="$(curl -s --path-as-is -o /dev/null -w '%{http_code}' "$base$path")"
    if [ "$status" = 401 ] && [ "$(echo_hits /api/smoke-)" = 0 ] && [ "$(echo_hits /media/photos/smoke)" = 0 ] \
        && [ "$(echo_hits '/theme/..')" = 0 ] && [ "$(echo_hits '/theme/%2e')" = 0 ]; then
        pass "$path without the cookie: 401, upstream never reached"
    else
        fail "$path without the cookie: $status"
    fi
done

# 6. The hub down: nothing gets through (Caddy answers 502), and data never reaches Brick Tidy
"${compose[@]}" stop hub >/dev/null 2>&1
status="$(curl -s -o /dev/null -w '%{http_code}' -H 'Cookie: hub_session=ok' "$base/api/hub-down")"
if [ "$status" != 200 ] && [ "$(echo_hits /api/hub-down)" = 0 ]; then
    pass "hub down: $status, upstream never reached"
else
    fail "hub down: $status, upstream hits $(echo_hits /api/hub-down)"
fi

# 7. No hub cookie or Cloudflare token in the gate's log, also when Brick Tidy is down (Caddy logs the request then)
"${compose[@]}" start hub >/dev/null 2>&1
for _ in $(seq 1 100); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' "$base/api/ready")" = 401 ] && break
    sleep 0.2
done
"${compose[@]}" stop brick-tidy >/dev/null 2>&1
status="$(curl -s -o /dev/null -w '%{http_code}' -H 'Cookie: hub_session=ok; other=SMOKE-SECRET-COOKIE' \
    -H 'Cf-Access-Jwt-Assertion: SMOKE-SECRET-TOKEN' -H 'Authorization: Bearer SMOKE-SECRET-BEARER' "$base/api/down")"
logs="$("${compose[@]}" logs gate 2>&1)"
if [ "$status" = 502 ] && printf '%s' "$logs" | grep -q '"/api/down"' && ! printf '%s' "$logs" | grep -q SMOKE-SECRET; then
    pass "Brick Tidy down: 502, logged without cookie, Cloudflare token or bearer"
else
    fail "Brick Tidy down: $status; secrets in the gate's log: $(printf '%s' "$logs" | grep -o 'SMOKE-SECRET-[A-Z]*' | sort -u | tr '\n' ' ')"
fi

if [ "$failed" = 0 ]; then echo "ALL PASSED"; else echo "SOME FAILED"; "${compose[@]}" logs gate | tail -20; fi
exit "$failed"
