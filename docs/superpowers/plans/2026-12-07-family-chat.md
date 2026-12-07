# Family chat Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Open WebUI on the NAS, on the Infomaniak AI API, behind a Caddy gate that lets in whoever the hub says is
logged in and has access to the app `chat`, as their own Open WebUI account.

**Architecture:** A new hub endpoint `GET /api/apps/{key}/forward-auth` answers Caddy's `forward_auth`: 200 with
`X-Hub-User` / `X-Hub-Name`, or a 302 to the hub's login, or 401/403/404. `deploy/chat/` holds the compose file
(gate + Open WebUI, Open WebUI unpublished), the Caddyfile and `.env.example`; `README_DOCKER.md` gets the set-up and
the check list for the NAS.

**Tech Stack:** FastAPI/SQLAlchemy (hub backend), pytest; Caddy 2 (`forward_auth`); Open WebUI (pinned tag); Docker
Compose on a Synology DS720+.

**Spec:** `docs/superpowers/specs/2026-12-07-family-chat-design.md`

## Global Constraints

- The app key is `chat`; the endpoint path is `/api/apps/{key}/forward-auth` (general for any key).
- `X-Hub-User: person-<id>@<COOKIE_DOMAIN>`; with no `COOKIE_DOMAIN`, `person-<id>@hub.local`.
- The endpoint **ignores the `Authorization` header**. Home: only the `hub_session` cookie. Outside (`Cf-Connecting-Ip`
  present): only `Cf-Access-Jwt-Assertion`, checked against the tile's `cf_audience` if set.
- Neither the cookie nor a Cloudflare token is ever logged.
- Open WebUI: pinned version tag, no published port, internal network shared only with the gate.
- Everything model-related goes through Infomaniak (chat, embeddings, images, speech to text; text to speech only if
  Infomaniak offers it, otherwise off). Web search, direct connections, community sharing, update check, model
  downloads: off.
- Memory limits: ~1 GB Open WebUI, 64 MB Caddy.
- Open WebUI's default stays: its admin can read all chats; the README says so.
- CI: `black --check backend tests client`, `flake8 … --max-line-length=120 --extend-ignore=E203,W503`,
  `cd backend && mypy app --ignore-missing-imports`, `pytest`.
- PR titles use a conventional prefix (`feat:` …). Work on branch `feat/family-chat`.

## Review Focus

1. Open WebUI's own `Authorization: Bearer <its token>` next to a valid hub cookie must still be 200, never a lockout
   (test in Task 1).
2. A client-sent `X-Hub-User` must never reach Open WebUI, logged in or not (smoke test in Task 3).
3. A fetch, a websocket or a POST without a login gets 401, never a 302 to an HTML login page (test in Task 2).
4. A name with characters outside latin-1 (emoji) must not break the response (test in Task 1).
5. Renewal must not loop when it doesn't take, and `next` must stay on the chat's own host even for an odd
   `X-Forwarded-Uri` (tests in Task 2).

---

### Task 0: Branch and spec

- [ ] **Step 1:** `git switch -c feat/family-chat`
- [ ] **Step 2:** Commit the spec and this plan:

```bash
git add docs/superpowers/specs/2026-12-07-family-chat-design.md docs/superpowers/plans/2026-12-07-family-chat.md
git commit -m "docs: family chat spec and plan"
```

### Task 1: The forward-auth endpoint: who, and whether they may

**Files:**
- Create: `backend/app/forward_auth.py`
- Modify: `backend/app/main.py` (include the router next to `apps_api.router`)
- Test: `tests/test_forward_auth.py`

**Interfaces:**
- Consumes: `auth.through_tunnel(request)`, `auth.person_for_token(db, token)`, `auth.COOKIE`,
  `cloudflare.person_for(request, db, audience)`, `models.Tile.by_key(db, key)`, `session_api.AppLogin`,
  `session_api.note_use(db, login)`, `config.settings()` (whatever accessor the other modules use for `Settings`).
- Produces: `router` (APIRouter, tag `apps`) with `GET /api/apps/{key}/forward-auth`;
  `def hub_user(person: models.Person) -> str`; `def header_name(name: str) -> str | None`;
  a test helper `chat_tile(db, *people, cf_audience=None)` in `tests/helpers.py` (tile "Chat",
  `local_url="https://chat.local.example.ch"`, `app_key="chat"`), used by Task 2.

- [ ] **Step 1: Write the failing tests** in `tests/test_forward_auth.py`:

```python
URL = "/api/apps/chat/forward-auth"

def test_a_logged_in_person_with_access(client, db, configure):
    configure(COOKIE_DOMAIN="local.example.ch")
    lena = make_person(db, "Lena"); chat_tile(db, lena)
    client.cookies.set("hub_session", auth.issue_tokens(lena)[0])
    r = client.get(URL)
    assert r.status_code == 200
    assert r.headers["x-hub-user"] == f"person-{lena.id}@local.example.ch"
    assert r.headers["x-hub-name"] == "Lena"

def test_without_cookie_domain(client, db):            # x-hub-user == f"person-{id}@hub.local"
def test_open_webuis_own_bearer_is_ignored(client, db):
    # cookie valid + Authorization: Bearer garbage -> 200
    # no cookie + Authorization: Bearer <valid hub token> -> 401 (a Bearer is never a login here)
def test_no_access(client, db):                         # person not on the tile -> 403, no x-hub-user header
def test_unknown_key(client, db):                       # /api/apps/nope/forward-auth with a valid cookie -> 404
def test_ended_logins(client, db):                      # after /api/logout, after token_version bump, after active=False -> 401
def test_from_outside(client, db, access):
    # mama with email on the tile; headers=outside(token()) -> 200, x-hub-user person-<mama.id>@…
    # THROUGH_TUNNEL + hub cookie only -> 401
def test_outside_with_the_tiles_own_audience(client, db, access):
    # tile.cf_audience = MEALS_AUD-style value; token for CF_AUD -> 401; token with aud=that value -> 200
def test_counts_as_use(client, db):                     # TileAccess.last_used_at set after a 200
def test_names_outside_latin1(client, db):
    # person "Mia 🌸" -> 200, x-hub-name == "Mia" (non-latin-1 characters dropped, then stripped)
    # person "🌸" -> 200 and no x-hub-name header
    # person "Jürg" -> header bytes are latin-1 "Jürg"
```

Fill in the bodies in the style of `tests/test_apps.py` (`make_person`, `bearer`, `outside`, `THROUGH_TUNNEL`).
Unauthenticated in this task means: **401** (Task 2 adds the redirects).

- [ ] **Step 2: Run them to see them fail.** `pytest tests/test_forward_auth.py -v` → FAIL (404 for the route / no
  `chat_tile`).
- [ ] **Step 3: Implement** in `backend/app/forward_auth.py`:
  - `_person(request, db, tile) -> models.Person | None`: through the tunnel `cloudflare.person_for(request, db,
    tile.cf_audience)`; at home `auth.person_for_token(db, request.cookies.get(auth.COOKIE))`. No `HTTPBearer`
    dependency: that is the Review Focus 1 difference from `session_api._login`.
  - `hub_user(person)`: as in Global Constraints.
  - `header_name(name)`: keep only latin-1 characters, strip, `None` if empty.
  - The route: unknown key → 404, no person → 401, not in `tile.people` → 403, all as `PlainTextResponse` with a
    one-line text in the hub's default language (de: "Nicht angemeldet." / "Kein Zugriff auf diese App." /
    "Unbekannte App."; en: "Not logged in." / "No access to this app." / "Unknown app."). On 200: `note_use` and
    commit, empty body, the two headers (`X-Hub-Name` left out when `None`).
- [ ] **Step 4: Run them to see them pass,** then the whole CI set (black, flake8, mypy, `pytest`).
- [ ] **Step 5: Commit** `feat(apps): forward-auth endpoint for apps behind a gate`.

### Task 2: Sending page loads through the hub (login and renewal)

**Files:**
- Modify: `backend/app/forward_auth.py`
- Modify: `README.md` (section "For apps": a paragraph on the forward-auth endpoint for apps that take their user from
  a header, with the headers, statuses, and "the Authorization header is ignored")
- Test: `tests/test_forward_auth.py`

**Interfaces:**
- Consumes: Task 1's route and `chat_tile`; `session_api._ends_soon(token)` (or move it to a shared place in
  `auth`, the builder's call); `settings.hub_public_url`, `settings.cookie_secure`.
- Produces: `RENEW_MARKER = "hub_renew_tried"`; `def back_to(tile: models.Tile, forwarded_uri: str | None) -> str`.

- [ ] **Step 1: Write the failing tests:**

```python
PAGE = {"Accept": "text/html,application/xhtml+xml", "X-Forwarded-Method": "GET", "X-Forwarded-Uri": "/c/abc?x=1"}

def test_a_page_load_without_login_goes_to_the_hub(client, db, configure):
    configure(HUB_PUBLIC_URL="https://home.local.example.ch"); chat_tile(db)
    r = client.get(URL, headers=PAGE, follow_redirects=False)
    assert r.status_code == 302
    assert r.headers["location"] == (
        "https://home.local.example.ch/?next=" + quote("https://chat.local.example.ch/c/abc?x=1", safe=""))

def test_no_redirect_for_fetches_posts_or_without_hub_url(client, db, configure):
    # Accept: application/json -> 401; X-Forwarded-Method: POST with html Accept -> 401;
    # websocket upgrade (Upgrade: websocket) -> 401; PAGE but HUB_PUBLIC_URL unset -> 401
def test_no_redirect_from_outside(client, db, configure, access):   # THROUGH_TUNNEL + PAGE, no token -> 401
def test_next_stays_on_the_chat(client, db, configure):
    # X-Forwarded-Uri "https://evil.example/x", "//evil.example/x", missing -> next is "https://chat.local.example.ch/"
def test_a_login_in_its_last_week_goes_through_the_hub_once(client, db, configure, monkeypatch):
    # TOKEN_LIFETIME patched as in tests/test_session.py; PAGE -> 302 to the hub with next,
    # Set-Cookie hub_renew_tried, Max-Age=86400, HttpOnly, Path=/, no Domain
    # same request with Cookie hub_renew_tried=1 -> 200 with x-hub-user
    # a fetch (Accept: application/json) in the last week -> 200, no redirect
    # a fresh login -> 200, no Set-Cookie
```

- [ ] **Step 2: Run them to see them fail.** `pytest tests/test_forward_auth.py -v` → the new tests FAIL (401/200
  instead of 302).
- [ ] **Step 3: Implement:**
  - `_page_load(request) -> bool`: `X-Forwarded-Method` (default the request's method) is GET, `Accept` contains
    `text/html`, and no `Upgrade` header.
  - `back_to(tile, forwarded_uri)`: scheme and host from `tile.local_url`; the path from `forwarded_uri` only if it
    starts with `/` and not `//`, else `/`.
  - No person, at home, a page load, `hub_public_url` set → 302 to `f"{hub_public_url}/?next={quote(back_to(...),
    safe='')}"`; otherwise 401 as before.
  - A person with access, at home, the cookie's token `_ends_soon`, a page load, no `hub_renew_tried` cookie → the
    same 302, setting `hub_renew_tried=1` (Max-Age 86400, Path `/`, HttpOnly, SameSite Lax, Secure per
    `cookie_secure`, no Domain). The use still counts (`note_use`).
  - The README paragraph.
- [ ] **Step 4: Run them to see them pass,** then the whole CI set.
- [ ] **Step 5: Commit** `feat(apps): forward-auth sends page loads through the hub to log in or renew`.

### Task 3: `deploy/chat/` and the set-up guide

**Files:**
- Create: `deploy/chat/compose.yaml`, `deploy/chat/Caddyfile`, `deploy/chat/.env.example`
- Create: `deploy/chat/smoke/compose.smoke.yaml`, `deploy/chat/smoke/fake_hub.py`, `deploy/chat/smoke/run.sh`
- Modify: `README_DOCKER.md` (new section "The family chat", after "The wall")

**Interfaces:**
- Consumes: Task 1/2's endpoint and headers.
- Produces: env names `GATE_PORT`, `HUB_INTERNAL_URL`, `INFOMANIAK_BASE_URL`, `INFOMANIAK_API_KEY`, plus one per
  Infomaniak model default (names the builder's call).

- [ ] **Step 1: Pin and verify Open WebUI.** From Open WebUI's release notes and source (`backend/open_webui/utils/auth.py`,
  `routers/auths.py`, `config.py`) of the newest release, settle and write down in the compose comments:
  - the tag, and whether a slim image without bundled models exists;
  - **that a token whose user differs from the trusted e-mail header is rejected** (look for the user-mismatch check
    in `get_current_user` or the socket auth). **If the newest release doesn't do this, stop and report to Andreas**
    (the spec's gate fallback needs his go-ahead);
  - how trusted-header sign-in creates accounts, and the variables for: new users active (`DEFAULT_USER_ROLE=user`),
    no login form, no sign-up other than via the header, sign-out redirect, offline mode / no update check, no
    direct connections, no community sharing, web search off, OpenAI-compatible embeddings, OpenAI-compatible image
    generation, OpenAI-compatible speech to text, text to speech;
  - Open WebUI's static paths that may skip the check (built assets, `/static/`, manifest, favicon).
- [ ] **Step 2: Look up the Infomaniak models** (Infomaniak AI API docs): the OpenAI-compatible base URL form,
  and model names for chat, embeddings, image generation, transcription, and whether text to speech exists. Put
  them as defaults in `.env.example`; text to speech off if there is none.
- [ ] **Step 3: Write the smoke test first.** `smoke/compose.smoke.yaml` runs the real `Caddyfile` with
  `fake_hub.py` (stdlib `http.server`: 200 with `X-Hub-User: person-1@hub.local` when the request carries the cookie
  `hub_session=ok`, else 401 with body `nope`) in place of the hub and an echo server (stdlib, answers with the
  request headers it got as JSON) in place of Open WebUI. `run.sh` brings it up and asserts with curl:
  - with the cookie and a client `X-Hub-User: person-99@evil` → upstream saw `person-1@hub.local`, once;
  - without the cookie and with a client `X-Hub-User` → 401 `nope`, upstream never reached;
  - a static path (one from Step 1) without the cookie → reaches upstream, without any `X-Hub-*` header.

  Run: `deploy/chat/smoke/run.sh` → FAIL (no Caddyfile yet).
- [ ] **Step 4: Write `Caddyfile`, `compose.yaml`, `.env.example`** as the spec's section 2 and Step 1 say: Caddy
  pinned, `auto_https off`, listen on `:80` published as `${GATE_PORT}`; `request_header -X-Hub-User` and
  `-X-Hub-Name` before everything; the static matcher; `forward_auth {$HUB_INTERNAL_URL} { uri
  /api/apps/chat/forward-auth; copy_headers X-Hub-User X-Hub-Name }`; `reverse_proxy open-webui:8080`. Open WebUI on
  an `internal: true` network shared with the gate only (the gate also on a default network to reach the hub and
  Open WebUI on one that reaches Infomaniak: the builder makes both work without publishing Open WebUI), named
  volume, `mem_limit` 1g / 64m, log rotation as in the hub's compose file.
- [ ] **Step 5: Run the smoke test and `docker compose -f deploy/chat/compose.yaml --env-file
  deploy/chat/.env.example config`.** Expected: all assertions pass; the config renders.
- [ ] **Step 6: `README_DOCKER.md` "The family chat"**: the spec's set-up steps 1–5 (tile with key `chat` and only
  the admin parent first; `HUB_PUBLIC_URL` needed; DSM proxy with the WebSocket custom header and a longer read
  timeout; Cloudflare route and Access; open it yourself first), that the admin can read everyone's chats, and the
  check list to run once on the NAS (spec "Testing", gate part, including the shared-browser switch).
- [ ] **Step 7: Commit** `feat(chat): Open WebUI behind the hub login (deploy/chat)`.

### Task 4: Finish

- [ ] **Step 1:** Whole CI set again; `deploy/chat/smoke/run.sh` again.
- [ ] **Step 2:** Push and open the PR (title `feat: family chat (Open WebUI behind the hub login)`), listing in the
  body the NAS check list as open items and the Open WebUI version picked.
