# Hub backend in Go — design

Date: 2026-12-16. Status: approved (2026-12-16).

Follows the moves of the survey and the inventory (family-inventory `docs/superpowers/specs/2026-12-15-go-backend-design.md`,
"the inventory design"). What those settled and this one doesn't mention applies here too.

## Why

The NAS has 1.75 GB RAM for ~25 containers and swaps heavily. The inventory's backend went from 76 to 9 MiB idle
(measured on a laptop). The hub is third. Every family app asks it who is logged in, so its start time and its memory
count for all of them; a mistake in it locks the family out of all of them.

## Goals

- A Go backend that is a drop-in replacement: same API, SQLite file, signing key, cookies and environment. The frontend
  and the hub's browser tests work unchanged.
- People, PINs, app access and settings survive the switch, in either direction. Having to log in once more after it is
  fine (Andreas, 2026-12-16); ordinary restarts and updates keep logins, as today.
- The other seven repositories test against the hub's published image, so no CI needs the hub's Python.
- At the end the Python backend is gone and the Go backend has the plain name.

## Non-goals

- New features, or changes to the frontend. The backend is frozen until the switch.
- Moving the Python client `client/` (`family-hub-client`): the apps still in Python log in through it. It stays, with
  its fake, until the last of them has moved.
- A migration runner. It comes with the first schema change (`0011`).

## Anti-goals (a failure even if it "works")

- Any weaker rule about who is logged in, who may manage, or what works from outside.
- A switch on the NAS that fails and leaves the family locked out until someone repairs it by hand.
- A database, key or photo cache the Python backend can't use any more, before Python is deleted.

## Approaches

**The backend:** one drop-in Go service beside the Python one, as twice before. Moving it in pieces (login first, wall
later) would run both at once: more memory, and PIN locks that live in one process's memory would no longer hold.

**How the other seven repositories start the hub in their browser tests:**

1. **Run the published image in Docker** — *Andreas's choice (2026-12-16).* No hub checkout, no Python environment for
   it. One small PR per repository. An unreleased hub change is tested by building the image locally.
2. Check out the hub and build it: always the newest source, but a slow Go and libvips build in seven CIs.
3. Pin the last Python hub: almost no work, but the apps would test against a hub nobody runs.

## The Go backend (`backend-go/`)

Commands:

| Command | For |
|---|---|
| `hub serve [--port N]` | the server |
| `hub healthcheck` | compose |
| `hub backup <path\|->`, `hub restore <path\|->` | the update script |
| `hub reset-pin <name>`, `hub confirm-email <name>` | the last resorts on the NAS, replacing `python -m app.reset_pin` and `app.confirm_email` |

The stack is the inventory's: Huma on `net/http`, sqlc, `mattn/go-sqlite3`, libvips. New: `golang.org/x/crypto/bcrypt`
and `golang-jwt/jwt` (*my call*). Image `ghcr.io/frankandreas/family-hub/backend-go` until Python is deleted.

### Contract

All routes, with methods, status codes, error codes, JSON fields, missing-or-`null`, headers and cookies as today.

- **Refusals come in today's order.** Changes without `X-Requested-With: hub`, then home only, login, manage cookie,
  parent, and only then a 422 for the body. A 422 matches by status; the page reads nothing else of it. It never repeats
  what was sent (a PIN).
- **Partial changes** tell "not sent" from "sent as null" (`PATCH /api/me`, people, tiles).
- **`/api/session` and `/api/apps/<key>/people`** leave out `email` (not `null`) unless the tile shares it.
- **The log** still has the line with `INITIAL PIN`. Never a PIN otherwise, nor a token, link or address.
- *My call:* `openapi.json` isn't published or compared. Nothing uses it, and nginx doesn't forward it.

### Logins: what must match exactly

- **Signing key:** the same `data/signing-key.pem` (PKCS8, mode 0600, made only when missing) and the same `kid`. A key file
  that can't be read stops the start; it is never replaced.
- **Tokens:** EdDSA only, same claims (`iss`, `sub` as text, `ver`, `exp`, `rev`, `typ`, `jti` or `sid`). Both
  backends sign with the same key, so logins normally survive the switch; that isn't a requirement.
- **Cookies:** same names, domain, path, lifetime, `SameSite`, `Secure`, `HttpOnly`. **When a browser sends two cookies of one
  name, the last counts**, as in Python; Go's own `r.Cookie` takes the first.
- **Cloudflare tokens:** RS256 only; `exp`, `aud` and `iss` required; the tile's own audience where it has one; keys kept for
  an hour and fetched again at most once a minute. Any failure means "not logged in".
- **Home or outside** is told only by `Cf-Connecting-Ip`. Outside, a hub login counts for nothing; at home, a Cloudflare
  token does.
- **PINs:** bcrypt as today (existing hashes stay valid, cost 12). One check per person at a time. Locks, known browsers and
  their counters as in `pins.py`. A wrong PIN is stored although the request fails.
- **Names and addresses** are compared by Python's `casefold`, not by lowercase: "Weiß" and "WEISS" are one name. A test
  compares Go with a list made by Python.
- **The gate** (`forward-auth`): the app's own `Authorization` header is ignored, `X-Hub-Name` is sent as Latin-1 bytes, the
  redirect goes only to the tile's own address.

### The rest

- **Mails** go out after the answer, one at a time. A stop waits for the ones handed over, within the stop's deadline.
  `MAIL_OUTBOX` stays: the browser tests of several repositories read it.
- **Links** (reset, confirm): limits, lifetimes, single use and clean-up as in `links.py`; claimed in one SQL step.
- **The last parent** can't become a child or inactive, also with two requests at once.
- **The wall:** weather, calendar and photos as today, including the last good answers and `WALL_HOSTS`.
- **Wall photos** go through the shared `pictures` package, which needs a small addition: a box (1920 × 1440) instead of a
  square, no thumbnail, and the colour profile kept (iPhone photos are Display P3). Released as `go/v0.2.0`. The cache's file
  names stay, so photos already scaled are used by both backends.

### Database

- Schema version `0010`. Go creates it in an empty database, identical to Alembic's, and refuses any other version.
- Values stored as SQLAlchemy stores them, foreign keys on, SQLite's default journal.
- One connection. bcrypt, pictures and calls to other servers never run while it is held.

### Deliberate differences

All are my calls:

1. **A PIN changed while the old one is being checked** makes that check fail. In Python the old PIN could still get a login
   in that moment.
2. **PINs are the digits 0 to 9.** Python also takes other scripts' digits.
3. **Transparent parts of a wall photo are white,** not black.
4. **Wall photos aren't byte-identical** to Pillow's. Tests compare format, size (± 1 px), orientation, profile and missing
   metadata.
5. **Stop:** requests still running get up to 8 seconds.

Further ones found while building are added here with their reason, or fixed.

## The switch on the NAS

Today's update script can't undo this switch. Its rollback puts an older image back under the *same* name; a new name in
`compose.yaml` counts as "nothing changed", and it ends with "no previous version to go back to". So, in this order:

1. **The script learns both backends.** Backup and restore look which backend the container has. It compares the running
   image with the one named in compose, so a changed name is an update, and it keeps the running image as the version to go
   back to. If the new backend doesn't get healthy, the old image and the database from just before come back by themselves.
   This is tested with real containers in both directions, including a Go image that never gets healthy.
2. **The healthcheck in compose works with both:** `hub healthcheck`, else the Python line. So the rolled-back Python backend
   is seen as healthy.
3. **The switch is one line,** the image name. Going back by hand is the same line.

Andreas copies the script first, then changes compose. `README_DOCKER.md` describes the steps, going back, and the new
commands for a lost PIN.

## Tests

- Each of the hub's Python tests gets a Go counterpart or a written reason, enforced in CI by the parity check.
- **Contract check:** one scripted session against both backends, comparing values, not shapes: a parent, a child, a second
  parent, an outside visitor, an app, the gate, the wall. Exceptions are named one by one.
- **Crossing over:** log in with Python, continue with Go on the same data folder, and back: people, PINs, app access and wall
  settings are there, a lock still holds, and a login ended with "Log out" stays ended. Logins needn't survive.
- **The fakes:** the Go hub is compared with the Python fake and the Go fake, so neither drifts from the real hub.
- **Browser tests** run against both backends in CI until Python is deleted. `e2e/serve.py` (cheap hashes, fake planner,
  two photos) is replaced for Go by the real image, a small Node planner and ready-made photos.
- The trial tools come from family-inventory commit `9f96093`.
- Memory is measured locally as for the inventory, for the record only.

## Rollout

1. **family-hub PR 1:** the addition to `pictures`. After its merge, the tag `go/v0.2.0`.
2. **family-hub PR 2:** `backend-go/`, trial tools, CI, the update script, `README_DOCKER.md`. A security review of the whole
   branch belongs to it.
3. **Andreas:** makes the `backend-go` package public, copies the script, changes compose, switches.
4. **When Andreas is content, family-hub PR 3:** CI publishes the Go image under both names; Python is no longer published.
   Its last image stays available by its `sha-…` tag, which is written into `README_DOCKER.md`. The NAS goes back to the
   plain name whenever it suits.
5. **One PR in each of seven repositories** (family-budget-dashboard, family-chore, family-inventory, family-planner,
   family-survey, fitness-tracker, meal-planer): the browser tests run `ghcr.io/frankandreas/family-hub/backend:latest`, pulled
   fresh in CI. `HUB_IMAGE` names another one, such as a local build. `HUB_DIR` and `HUB_PYTHON` go.
6. **family-hub PR 4, after all seven are merged:** deletes the Python backend, its tests and the trial tools; `backend-go/`
   becomes `backend/`. `client/` and its tests stay, and run against the Go hub.
7. Once the NAS uses the plain name, `backend-go` leaves the CI and Andreas deletes that package.

Merging, the NAS and package visibility are Andreas's.

## Left to the builder

- Package layout in `internal/`, test helpers, how the work is split into commits.
- How the script finds the image named in compose on the NAS's older `docker-compose`.
