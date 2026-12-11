# Brick Tidy in the family suite: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Brick Tidy gets the family apps' look (`family-hub-theme`), each person's hub theme when it runs behind the
hub's gate, a theme picker when it runs standalone, and an optional gate `deploy/brick-tidy`.

**Architecture:** The hub's forward-auth also answers `X-Hub-Theme`. brick-tidy (plain HTML/JS, no build) loads the
vendored `theme.css` natively, and its `/api/viewer` tells the page which hub theme reached it, if any. A Caddy gate in
family-hub `deploy/brick-tidy/` copies the header through.

**Tech Stack:** FastAPI and pytest in both repos; Caddy 2.11.9; plain CSS/JS in brick-tidy.

**Spec:** `docs/superpowers/specs/2026-12-11-brick-tidy-design.md` (family-hub)

## Global Constraints

- Themes: exactly `aurora`, `light`, `pastel`; the default is `aurora`. The storage key is `family-theme`.
- Theme release: `theme-v1.1.1`, at
  `https://github.com/FrankAndreas/family-hub/releases/download/theme-v1.1.1/family-hub-theme-1.1.1.tgz`.
- Tile key `bricks`; gate port `8088`; the gate's service and container are named `brick-tidy` for the app (nas-update.sh).
- The gate strips incoming `X-Hub-User`, `X-Hub-Name` and `X-Hub-Theme` before anything else.
- No Tailwind, Node or build step in brick-tidy. brick-tidy must start and work without the hub.
- PR titles use conventional prefixes (`feat:`, `fix:`, `docs:`). Push and open the PR when a part is done.
- Code comments and docs follow each repo's existing plain-English style.

## Review Focus

1. **A header sent from outside on a standalone instance** (`X-Hub-Theme: evil<script>`): `/api/viewer` returns `null`
   and the picker shows. Pinned by `test_viewer_ignores_unknown_theme` (Task 2).
2. **A header from the client passed through the gate**: the client's own `X-Hub-Theme` never reaches brick-tidy, and
   only the hub's does. Pinned by the smoke check "client X-Hub-Theme is replaced" (Task 4).
3. **Photo highlight boxes in the light themes** (`.box.wanted` / `.box.found` on a bright photo with `light` /
   `pastel`): the boxes stay clearly visible. Pinned by the screenshot check in Task 3, step 6.
4. **The first load after the update with an old service worker** (cache `brick-tidy-v1`): the new CSS and the theme
   files arrive. The cache is bumped to `brick-tidy-v2`, and the theme files are in `SHELL` (Task 3).
5. **The hub is down while brick-tidy is behind the gate**: the gate answers with an error and brick-tidy's data is not
   reachable. Pinned by the smoke check "hub down → 502/503, nothing reaches the app" (Task 4).

---

## Part A — family-hub PR 1: `feat(apps): forward-auth sends the person's theme`

### Task 1: `X-Hub-Theme` in forward-auth

**Files:**
- Modify: `backend/app/forward_auth.py` (the 200 response headers in `forward_auth`)
- Test: `tests/test_forward_auth.py`

**Interfaces:**
- Produces: header `X-Hub-Theme: <person.theme_or_default()>` on every 200 from `/api/apps/{key}/forward-auth`.

- [ ] **Step 1: Write the failing tests**

```python
def test_sends_the_persons_theme(client, db):
    lena = make_person(db, "Lena")
    lena.theme = "pastel"
    chat_tile(db, lena)
    log_in(client, lena)
    assert client.get(URL).headers["x-hub-theme"] == "pastel"


def test_sends_the_default_theme_when_none_picked(client, db):
    lena = make_person(db, "Lena")
    chat_tile(db, lena)
    log_in(client, lena)
    assert client.get(URL).headers["x-hub-theme"] == "aurora"


def test_no_theme_without_access(client, db):
    lena = make_person(db, "Lena")
    chat_tile(db)           # Lena has no access
    log_in(client, lena)
    r = client.get(URL)
    assert r.status_code == 403 and "x-hub-theme" not in r.headers
```

Check how `chat_tile` in `tests/helpers.py` takes people, and adapt the no-access call to it. `db.commit()` after
setting the theme if `make_person` doesn't flush.

- [ ] **Step 2: Run them, expect FAIL** — `pytest tests/test_forward_auth.py -k theme -v` → KeyError `x-hub-theme`.
- [ ] **Step 3: Add `headers["X-Hub-Theme"] = person.theme_or_default()`** next to `X-Hub-User` in `forward_auth`.
  Update the module docstring line that lists what the gate passes on.
- [ ] **Step 4: Run the whole suite** — `pytest -q` → all pass. The chat's Caddyfile copies only `X-Hub-User X-Hub-Name`,
  so the chat is unchanged; run `deploy/chat/smoke/run.sh` if Docker is available, and expect all PASS.
- [ ] **Step 5: Commit, push, open the PR** — `feat(apps): forward-auth sends the person's theme`. Include the spec in
  this PR (it is already committed on `feat/brick-tidy-theme`, along with this plan).

---

## Part B — brick-tidy PR: `feat: family look with the hub's themes`

Work in `/home/andreas/work/brick-tidy` on branch `feat/family-theme`.

### Task 2: Vendored theme files and `/api/viewer`

**Files:**
- Create: `scripts/update-theme.sh`, `frontend/theme/{theme.css,theme-init.js,VERSION,fonts/nunito-latin.woff2,fonts/OFL.txt}`
- Create: `backend/app/api/viewer.py`; Modify: `backend/app/main.py` (include the router)
- Test: `backend/tests/test_viewer.py`

**Interfaces:**
- Produces: `GET /api/viewer` → `{"theme": "aurora" | "light" | "pastel" | null}`, from request header `X-Hub-Theme`.
  `THEMES = ("aurora", "light", "pastel")` in `viewer.py`.
- Produces: static `/theme/theme.css`, `/theme/theme-init.js`, `/theme/fonts/nunito-latin.woff2`.

- [ ] **Step 1: Write `scripts/update-theme.sh <version>`.** It downloads the release `.tgz` (URL pattern from Global
  Constraints, with the version substituted) into a temp dir, extracts it, and copies `package/theme.css`,
  `package/theme-init.js` and `package/fonts/{nunito-latin.woff2,OFL.txt}` into `frontend/theme/`. It writes the
  version to `frontend/theme/VERSION`. Use `set -euo pipefail`, and `curl -fsSL`. Check the tarball's top folder name
  first, since npm packs use `package/`.
- [ ] **Step 2: Run it** — `scripts/update-theme.sh 1.1.1` → the files exist; `VERSION` reads `1.1.1`;
  `grep -c -- '--fh-' frontend/theme/theme.css` → more than 100.
- [ ] **Step 3: Write the failing tests** in `backend/tests/test_viewer.py`:

```python
def test_viewer_without_hub(client):
    assert client.get("/api/viewer").json() == {"theme": None}

def test_viewer_with_hub_theme(client):
    assert client.get("/api/viewer", headers={"X-Hub-Theme": "pastel"}).json() == {"theme": "pastel"}

def test_viewer_ignores_unknown_theme(client):
    assert client.get("/api/viewer", headers={"X-Hub-Theme": "evil<script>"}).json() == {"theme": None}

def test_theme_files_are_served(client, settings):   # use the fixture that gives the app a frontend_dir
    assert client.get("/theme/theme.css").status_code == 200
    assert client.get("/theme/theme-init.js").status_code == 200
```

If the test app has no `frontend_dir`, point the last test's settings at the repo's `frontend/` folder, the way
conftest builds `Settings`.
- [ ] **Step 4: Run, expect FAIL** — `cd backend && .venv/bin/python -m pytest tests/test_viewer.py -v` → 404s.
- [ ] **Step 5: Implement `viewer.router`** with `@router.get("/api/viewer") def viewer(x_hub_theme: str | None = Header(None)) -> dict`,
  returning the theme only if it is in `THEMES`. Add a docstring saying it is only cosmetic and that behind the gate
  only the hub sets it. Include the router in `create_app` before the `/` mount.
- [ ] **Step 6: Run all tests** — `.venv/bin/python -m pytest -q` → all pass.
- [ ] **Step 7: Commit** — `feat: vendored family-hub-theme 1.1.1 and /api/viewer`.

### Task 3: Restyle onto the theme, add the picker, update the service worker

**Files:**
- Modify: `frontend/index.html`, `frontend/style.css`, `frontend/app.js`, `frontend/sw.js`, `README.md`

**Interfaces:**
- Consumes: `/api/viewer` and `/theme/*` (Task 2).
- Produces: `applyTheme(name)` in `app.js` (same behaviour as the package's `index.js`: unknown → `aurora`, sets
  `data-theme` on `<html>`, stores `family-theme`, sets `meta[name=theme-color]` from `--fh-theme-color`).

- [ ] **Step 1: `index.html`.** The first element in `<head>` is `<script src="theme/theme-init.js"></script>`. Link
  `theme/theme.css` before `style.css`. Leave `theme-color` content as-is (theme-init overwrites it).
- [ ] **Step 2: `style.css`.** Delete the `:root` palette and the `prefers-color-scheme` block, and the `body`
  background, colour and font that `theme.css` now sets. Map every colour to the roles: `--bg`→`--fh-page`,
  `--surface`→`--fh-surface`, `--text`→`--fh-ink`, `--muted`→`--fh-muted`, `--border`→`--fh-line`,
  `--accent`→`--fh-accent`, `--ok`→`--fh-success`, `--warn`→`--fh-warning`, `--radius`→`--fh-radius-card`
  (`--fh-radius-control` for inputs/buttons). Primary buttons (`button.primary`, `.button.primary`) take the
  `.btn-primary` look (the gradient `--fh-button-from/to`, `--fh-on-accent`, the greyed disabled state). Cards take
  the `.glass-card` look. Inputs use `--fh-field` with a focus ring in `--fh-accent`. Text on solid state fills
  (`.tag.ok`, `.tag.warn`, `.badge`) uses `--fh-page`. `.box.wanted`/`.box.found`/`.box.selected` use
  `--fh-accent`/`--fh-success`/`--fh-accent-2`, with an outer contrast outline (for example
  `box-shadow: 0 0 0 1px var(--fh-page)`) so they show on any photo. No hex colours remain except inside
  `swatch` (data).
- [ ] **Step 3: `app.js`.** Add `applyTheme`. On start, fetch `/api/viewer`:
  - If there is a theme, call `applyTheme(theme)` and don't render the picker.
  - If it returns `null`, or the fetch fails, render a picker in the top bar: a `<select aria-label="Theme">` with
    Aurora / Hell / Pastell, `value` = the current `data-theme`, whose `change` event calls `applyTheme`.
  Its labels are in English like the rest of the UI: "Aurora", "Light", "Pastel".
- [ ] **Step 4: `sw.js`.** `CACHE = "brick-tidy-v2"`; add `theme/theme.css`, `theme/theme-init.js` and
  `theme/fonts/nunito-latin.woff2` to `SHELL`.
- [ ] **Step 5: Check it runs** — start uvicorn (README "Local development"), then:
  - `curl -s localhost:8080/api/viewer` → `{"theme":null}`
  - `curl -s -H 'X-Hub-Theme: light' localhost:8080/api/viewer` → `{"theme":"light"}`
  - `grep -nE '#[0-9a-fA-F]{3,6}\b' frontend/style.css` → no colour hex left.
- [ ] **Step 6: Look at it in all three themes** (run skill or a headless browser). Take screenshots of the home page,
  a project's Missing tab and Find bricks with a photo with boxes, in `aurora`, `light` and `pastel` (set
  `localStorage['family-theme']` and reload). Expect readable text and buttons, and boxes clearly visible on the
  photo, in each. Check that the picker shows and switches. Save the screenshots in the scratchpad and list them
  in the PR.
- [ ] **Step 7: README.** Add a "Family look and the hub" section: the themes and the picker, behind family-hub's gate
  (`deploy/brick-tidy` there) each person's hub theme with no picker, `scripts/update-theme.sh <version>` to update.
  Add a warning: reachable from outside without a gate, anyone can use the AI keys.
- [ ] **Step 8: Run tests, commit, push, open the PR** — `pytest -q` passes; PR `feat: family look with the hub's themes`.

---

## Part C — family-hub PR 2: `feat(bricks): Brick Tidy behind the hub login (deploy/brick-tidy)`

### Task 4: The gate, its smoke test and the docs

**Files:**
- Create: `deploy/brick-tidy/{compose.yaml,Caddyfile,.env.example}`, `deploy/brick-tidy/smoke/{run.sh,compose.smoke.yaml}`
- Reuse: `deploy/chat/smoke/fake_hub.py`. Either extend it to also answer `X-Hub-Theme`, or copy it, whichever keeps
  the chat smoke unchanged.
- Modify: `README_DOCKER.md` (new section "Brick Tidy", after "The family chat"; the port list in the intro)

**Interfaces:**
- Consumes: `X-Hub-Theme` from forward-auth (Task 1); brick-tidy's `/api/viewer` and static paths (Tasks 2–3).

- [ ] **Step 1: `Caddyfile`**, modelled on `deploy/chat/Caddyfile` (the same global options and log filter):
  1. `request_header -X-Hub-User`, `-X-Hub-Name`, `-X-Hub-Theme`.
  2. `@static path /theme/* /style.css /app.js /sw.js /manifest.webmanifest /icon.svg /icon-*.png /apple-touch-icon.png`
     → `reverse_proxy brick-tidy:8080`, with no hub check. `/`, `/index.html`, `/api/*` and `/media/*` are **not**
     static.
  3. `forward_auth {$HUB_INTERNAL_URL} { uri /api/apps/bricks/forward-auth; copy_headers X-Hub-Theme }`.
  4. `reverse_proxy brick-tidy:8080`.
- [ ] **Step 2: `compose.yaml`.** It has two services.
  - `gate`: `caddy:2.11.9-alpine`, `container_name: bricks-gate`, ports `${GATE_PORT:?}:80`, the Caddyfile
    mounted read-only, `HUB_INTERNAL_URL`, and the networks `inside` and default.
  - `brick-tidy`: `ghcr.io/frankandreas/brick-tidy:latest`, `container_name: brick-tidy`, `user: ${PUID}:${PGID}`,
    `./data:/data`, `env_file: .env`, `DATA_DIR=/data`, no ports, the networks `inside` (internal) and `outbound`,
    `restart: unless-stopped`.

  The header comment says how to move from the standalone `docker-compose.nas.yml` in the same folder (keep `./data`
  and `.env`, add `GATE_PORT=8088` and `HUB_INTERNAL_URL`, `docker-compose up -d`), and that `nas-update.sh` keeps
  working because the service is still `brick-tidy`. `.env.example` lists `GATE_PORT=8088`, `HUB_INTERNAL_URL`,
  `PUID`/`PGID` and points to brick-tidy's `.env.example` for the app's own keys.
- [ ] **Step 3: Check the compose file** — `docker compose -f deploy/brick-tidy/compose.yaml --env-file deploy/brick-tidy/.env.example config -q`
  → exit 0.
- [ ] **Step 4: Smoke test `deploy/brick-tidy/smoke/run.sh`** (like the chat's: the fake hub, an echo server as
  `brick-tidy`, port `18088`). Expect PASS for each of these checks:
  - no cookie, page load `/` → 302 to the hub; `/api/projects` → 401; nothing reached the echo server
  - cookie for a person without access → 403
  - cookie `ok` → 200, and the echo server saw `X-Hub-Theme` with the fake hub's value
  - a client `X-Hub-Theme: evil` with cookie `ok` → the echo server saw only the hub's value ("client X-Hub-Theme is
    replaced"); without a cookie, it is stripped from static requests too
  - `/style.css` and `/theme/theme.css` without a cookie → 200 from the echo server, with no hub call
  - `/media/photos/x.jpg` without a cookie → 401
  - hub stopped → `/api/projects` is not 200 and doesn't reach the echo server ("hub down → 502/503, nothing reaches
    the app")

  Run it → all PASS; run `deploy/chat/smoke/run.sh` again → all PASS.
- [ ] **Step 5: `README_DOCKER.md`.** Add a "Brick Tidy" section, in the style of "The family chat":
  - what it is
  - the NAS folder (the existing `/volume1/docker/brick-tidy`, and the move from standalone)
  - `.env`
  - the tile in hub Settings: name "Brick Tidy", icon 🧱, key `bricks`, who may use it
  - DSM reverse proxy `lego.local.<domain>` → 8088
  - Cloudflare for outside, as for the chat
  - the smoke test
  - the theme comes from the hub

  Add 8088 to the port list in the intro.
- [ ] **Step 6: Run the hub tests, commit, push, open the PR** — `pytest -q`; PR
  `feat(bricks): Brick Tidy behind the hub login (deploy/brick-tidy)`.

---

After all three PRs: update memory (`themes-rollout.md`: brick-tidy is now in scope), and add a note on what's still
to check on the real NAS.
