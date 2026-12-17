#!/usr/bin/env bash
# Smoke test of the chat gate (deploy/chat/Caddyfile): starts it with a fake hub and an echo server in place of
# Open WebUI, checks what reaches Open WebUI, and removes everything again. Needs Docker, curl and python3.
# Usage: deploy/chat/smoke/run.sh   (from any folder; SMOKE_PORT=18087 by default)
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export SMOKE_PORT="${SMOKE_PORT:-18087}"
base="http://127.0.0.1:${SMOKE_PORT}"
compose=(docker compose -p "chat-smoke-$$" -f "$here/compose.smoke.yaml")

# Without it Docker would make an empty folder of that name for the mount
[ -f "$here/../Caddyfile" ] || { echo "FAIL  no Caddyfile in $(dirname "$here")"; exit 1; }

cleanup() { "${compose[@]}" down -v --remove-orphans >/dev/null 2>&1 || true; }
trap cleanup EXIT

failed=0
pass() { echo "PASS  $1"; }
fail() { echo "FAIL  $1"; failed=1; }

# How often the echo server (Open WebUI's stand-in) saw a path
echo_hits() { "${compose[@]}" logs --no-log-prefix open-webui 2>/dev/null | grep -cF "ECHO GET $1" || true; }

# The X-Hub-* headers the echo server got, from its JSON answer, as "name=value" lines
hub_headers() {
    python3 -c '
import json, sys
for name, value in json.load(sys.stdin)["headers"]:
    if name.lower().startswith("x-hub-"):
        print(f"{name.lower()}={value}")
'
}

"${compose[@]}" up -d --quiet-pull >/dev/null
# Ready once the echo server answers a static path and the fake hub refuses a request without the cookie
for _ in $(seq 1 100); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' "$base/_app/immutable/ready.js")" = 200 ] \
        && [ "$(curl -s -o /dev/null -w '%{http_code}' "$base/ready")" = 401 ] && break
    sleep 0.2
done

# 1. With a login: Open WebUI gets the hub's user once, never the client's, and no theme the client made up
out="$(curl -s -H 'Cookie: hub_session=ok' -H 'X-Hub-User: person-99@evil' -H 'X-Hub-Name: Mallory' \
    -H 'X-Hub-Theme: forged' "$base/c/1")"
got="$(printf '%s' "$out" | hub_headers || true)"
if [ "$got" = $'x-hub-user=person-1@hub.local\nx-hub-name=Anna' ] \
    || [ "$got" = $'x-hub-name=Anna\nx-hub-user=person-1@hub.local' ]; then
    pass "with the cookie, upstream saw person-1@hub.local once (not the client's headers, no X-Hub-Theme)"
else
    fail "with the cookie, upstream saw: ${got:-<no X-Hub-* headers>} (answer: $out)"
fi

# 2. Without a login: the hub's 401 goes back, Open WebUI never sees the request
out="$(curl -s -w ' %{http_code}' -H 'X-Hub-User: person-99@evil' "$base/api/no-login")"
status="${out##* }" body="${out% *}"
if [ "$status" = 401 ] && [ "$body" = nope ] && [ "$(echo_hits /api/no-login)" = 0 ]; then
    pass "without the cookie: 401 nope, upstream never reached"
else
    fail "without the cookie: $status '$body', upstream hits $(echo_hits /api/no-login)"
fi

# 2b. The hub asks for a renewal: its 302 and its cookie reach the browser, Open WebUI never sees the request
hdrs="$(curl -s -D - -o /dev/null -H 'Cookie: hub_session=renew' "$base/c/renew")"
if printf '%s' "$hdrs" | head -1 | grep -q ' 302' \
    && printf '%s' "$hdrs" | grep -qi '^location: https://home.local.example.ch/?next=x'$'\r''$' \
    && printf '%s' "$hdrs" | grep -qi '^set-cookie: hub_renew_tried=1; Max-Age=86400; Path=/; HttpOnly'$'\r''$' \
    && [ "$(echo_hits /c/renew)" = 0 ]; then
    pass "renewal: 302 to the hub with its Set-Cookie, upstream never reached"
else
    fail "renewal: $(printf '%s' "$hdrs" | tr '\r\n' '  '), upstream hits $(echo_hits /c/renew)"
fi

# 2c. A name with an umlaut (latin-1 in the header) reaches Open WebUI intact
got="$(curl -s -H 'Cookie: hub_session=jurg' "$base/c/jurg" | python3 -c '
import json, sys
for name, value in json.load(sys.stdin)["headers"]:
    if name.lower() == "x-hub-name":
        print(value)
' || true)"
if [ "$got" = "Jürg" ]; then
    pass "latin-1 name: upstream got Jürg intact"
else
    fail "latin-1 name: upstream got '${got:-<nothing>}'"
fi

# 3. Open WebUI's built files: no login needed, and still no X-Hub-* header
for path in /_app/immutable/chunks/smoke.js /static/favicon.png /favicon.png /manifest.json; do
    status="$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Hub-User: person-99@evil' "$base$path")"
    got="$(curl -s -H 'X-Hub-User: person-99@evil' -H 'X-Hub-Name: Mallory' -H 'X-Hub-Theme: forged' "$base$path" \
        | hub_headers || true)"
    if [ "$status" = 200 ] && [ -z "$got" ]; then
        pass "static $path without the cookie reaches upstream, without X-Hub-* headers"
    else
        fail "static $path: $status, X-Hub-* upstream: ${got:-none}"
    fi
done

# 4. A static prefix doesn't open other paths
for path in /static/../api/smoke-dots /static/%2e%2e/api/smoke-encoded /_app/immutable/../../api/smoke-app; do
    status="$(curl -s --path-as-is -o /dev/null -w '%{http_code}' "$base$path")"
    if [ "$status" = 401 ] && [ "$(echo_hits /api/smoke-)" = 0 ] && [ "$(echo_hits '/static/..')" = 0 ] \
        && [ "$(echo_hits '/static/%2e')" = 0 ] && [ "$(echo_hits '/_app/immutable/..')" = 0 ]; then
        pass "$path without the cookie: 401, upstream never reached"
    else
        fail "$path without the cookie: $status"
    fi
done

# 5. Open WebUI's sign-out leads to the hub's logout at home, to Cloudflare Access's from outside
loc="$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "$base/hub-logout")"
[ "$loc" = "302 https://home.local.example.ch/logout?next=https://chat.local.example.ch/" ] \
    && pass "sign-out at home: $loc" || fail "sign-out at home: $loc"
loc="$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' -H 'Cf-Connecting-Ip: 192.0.2.1' "$base/hub-logout")"
[ "$loc" = "302 $base/cdn-cgi/access/logout" ] && pass "sign-out from outside: $loc" || fail "sign-out from outside: $loc"

# 6. No Tether (people's own connections), even with a login
status="$(curl -s -o /dev/null -w '%{http_code}' -H 'Cookie: hub_session=ok' "$base/api/v1/tether/connect")"
if [ "$status" = 403 ] && [ "$(echo_hits /api/v1/tether)" = 0 ]; then
    pass "Tether: 403, upstream never reached"
else
    fail "Tether: $status, upstream hits $(echo_hits /api/v1/tether)"
fi

# 7. No hub cookie or Cloudflare token in the gate's log, also when Open WebUI is down (Caddy logs the request then)
"${compose[@]}" stop open-webui >/dev/null 2>&1
status="$(curl -s -o /dev/null -w '%{http_code}' -H 'Cookie: hub_session=ok; other=SMOKE-SECRET-COOKIE' \
    -H 'Cf-Access-Jwt-Assertion: SMOKE-SECRET-TOKEN' -H 'Authorization: Bearer SMOKE-SECRET-BEARER' "$base/c/down")"
logs="$("${compose[@]}" logs gate 2>&1)"
if [ "$status" = 502 ] && printf '%s' "$logs" | grep -q '"/c/down"' && ! printf '%s' "$logs" | grep -q SMOKE-SECRET; then
    pass "Open WebUI down: 502, logged without cookie, Cloudflare token or bearer"
else
    fail "Open WebUI down: $status; secrets in the gate's log: $(printf '%s' "$logs" | grep -o 'SMOKE-SECRET-[A-Z]*' | sort -u | tr '\n' ' ')"
fi

if [ "$failed" = 0 ]; then echo "ALL PASSED"; else echo "SOME FAILED"; "${compose[@]}" logs gate | tail -20; fi
exit "$failed"
