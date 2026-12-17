# Hub backend in Go — design

Date: 2026-12-16. Status: approved (2026-12-16).

> **Outcome (2026-12-17):** Go replaced Python. The Go backend runs on the NAS since 2026-12-17 (`backend-go:latest`),
> and the Python backend, its tests and the trial tools (parity list, contract check, schema dump, memory script) are
> deleted (last commit with them: `1d411b4`, last Python image `backend:sha-3d12214`); `backend-go/` is now `backend/`.
> Memory on a laptop: 44 MiB at rest and 51 after showing 12 photos, instead of Python's 103 and 118.
>
> Other than planned:
> - The image is published under both names, `backend` and `backend-go`, until the NAS uses the plain one.
> - Python stays in the repository for the apps' client package (`client/`) and its tests, which now hold its fake
>   against the hub's image instead of the Python backend, and for the stand-ins of the deploy smoke tests (`deploy/`).
> - `nas-update.sh` can still back up and restore through a running Python container, for installations that come from
>   Python; `scripts/test-nas-update.sh` takes Python from its last published image.
> - `docker-compose.yml`'s healthcheck asks the Go backend alone; README_DOCKER.md ("Coming from the Python backend")
>   gives the line that fits both, for an installation that still runs Python or goes back to it.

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

The first five were planned, the others were found while building and accepted. The contract check names each one it can see
(`ALLOWED`, `STORED` and `ASKED` in `scripts/contract_session.py`) and fails on any other. "Python" is the old backend.

**Logins and PINs**

- **A PIN changed while the old one is being checked** makes that check fail. In Python the old PIN could still get a login in
  that moment.
- **Other changes during a PIN check** count too: a person made inactive meanwhile gets a 401, and changing one's own PIN is
  refused if someone else set a new one meanwhile. Python would overwrite that new PIN.
- **A known browser forgotten during the check:** a wrong PIN then counts against the person. Python fails with a 500.
- **PINs are the digits 0 to 9.** Python also takes other scripts' digits, which no keypad here has.
- **The hash of a new PIN begins with `$2a$`,** Python's with `$2b$`. It is the same algorithm, and each backend reads the
  other's hashes, so the way back stays open.
- **A login that was ended stays on the list of ended ones for 30 days and an hour from the logout,** and a second logout makes it
  longer. In Python a renewed copy of the login could outlive the entry and count again.
- **Changes of people, tiles and the wall's settings look at the asking parent again** when they are stored: who was made a child,
  made inactive or logged out everywhere a moment before is refused (401 or 403). Python goes by the start of the request. A
  plain "Log out" in that moment isn't noticed by either.
- **A login token must have all its claims, in their right kinds.** Python also takes a version written as text, for example.
  Only the hub's own key could sign such a token, and the hub never does.
- **A browser's `hub_device` cookie that can't be sent back unchanged** is replaced by a new one. The hub never made such a
  value, and Go can't write it.
- **An empty `hub_renew_tried` cookie** counts as none. The hub always writes "1".
- **A cleared cookie** expires in 1970 instead of now. Both are over.
- **Odd white space around a cookie's value** (other than space and tab) isn't cut off. None of the hub's cookies has any.

**Requests**

- **`PATCH /api/me` checks who is asking before it reads the body,** like every other route; Python reads the body first, so a
  bad body from somebody not logged in gets 422 there and 401 here (stricter). The contract check needs no entry: it only
  sends bad bodies when logged in, and not-logged-in calls with a good one, where both answer 401.
- **A path with a slash at its end is a 404.** Python sends the browser on to the path without it; no page or app uses one.
- **`/openapi.json`, `/docs` and `/redoc` don't exist.** Nothing uses them, and nginx never let them through.
- **Numbers and true or false must be written as JSON's own.** Python also takes `"5"`, `"true"`, or 1 for true. The pages send
  the right kind.
- **A whole number must be written without `.0`,** in a body (`5.0`) and in a path (`1.0`, or with a space before it): otherwise
  a 422.
- **Whole degrees of the wall's place are answered as `47`,** not `47.0`. To JavaScript it is the same number.
- **A number far too large in a path** is a 422. Python fails with a 500.
- **Half a character (`\ud800`) in a text** becomes the replacement character U+FFFD. Python fails with a 500.
- **A body that isn't UTF-8 is a 422:** Python says 400, and it takes UTF-16, a byte order mark and a type that names two
  charsets. Browsers send plain UTF-8.
- **A body above 1 MB is a 413.** Python has no limit; nothing the hub takes is near it.
- **Every 500 is JSON,** also the gate's. Python sends the text `Internal Server Error`. Apps look only at the status.
- **The `Allow` header of a 405** names all methods of the path. Python names one of them.
- **`%2F` in a path** doesn't split it. Both backends answer 404, but Go with the code of the missing app or photo.
- **The log has no line for each request,** only starts, faults and warnings.

**Photos and wall**

- **Transparent parts of a photo are white,** not black.
- **Photos aren't byte-identical** to Pillow's. Tests compare format, size (± 1 px), orientation, profile and missing metadata.
- **Photos in print colours (CMYK) without a colour profile look less glaring,** because libvips converts them in another way.
- **A picture of another format that is only named `.jpg`** (a GIF) isn't shown: a 404. Only the formats the wall lists are read.
- **A photo has no `ETag` and no `Last-Modified`.** Python's change each time it is served, so no browser could use them.
  `Cache-Control` is the same.
- **A part of a photo (`Range`) can't be asked for;** the whole one comes. The wall never asks for parts.
- **A full or read-only disk** makes a photo that isn't in the cache a 404. It is logged once and tried again at the next request.
  Python answers 500, or takes the photo for broken until the next start.
- **File names that aren't UTF-8 are shown.** In Python one such name makes the whole list a 500. **Pipes and the like** named as
  photos are a 404; Python would wait for them for ever.
- **The calendar takes the planner's way of writing times,** not every form Python reads. A title must be text and `all_day` true or
  false; anything else counts as a failed answer, so the last good one stays.
- **Weather and calendar have 5 seconds for the whole answer and 4 MiB at most.** Python's 5 seconds are for each step.

**Mails, commands and other servers**

- **An apostrophe in a mail's HTML is written `&#39;`,** Python's is `&#x27;`. Quotes differ alike. Readers see the same.
- **Sending a mail may take 20 seconds in all.** In Python each step may.
- **The commands for a lost PIN or address** are `hub reset-pin` and `hub confirm-email`. They say the same as Python's, but put a name
  with special characters between quotes as it is.
- **`hub restore` refuses a backup that isn't a hub's.** Before it replaces a database too damaged to be read, it keeps a copy of
  it, with its journal and log.
- **The planner is asked with the User-Agent `family-hub`,** as Open-Meteo and Resend are. Python told it its library's name.
- **Cloudflare's keys are asked for with Go's own User-Agent** (`Go-http-client/1.1`). If Cloudflare refused it, logins from outside
  would fail, so the checklist for the NAS has a login from outside.
- **Requests to other servers take compressed answers and keep the connection open.** That is how Go's library works.

**Start and stop**

- **Stop:** requests still running, and mails not yet sent, get up to 8 seconds. Docker ends the backend after 10.
- **A `COOKIE_DOMAIN` that no cookie can carry stops the start,** and the message names it. Python starts, but browsers then refuse
  the cookie and the apps see no login. The cost: a typo in `.env` keeps the hub down until it is fixed.
- **The signing key is read before the database is set up,** so a start with a broken key leaves the database alone.

## The switch on the NAS

The update script from before can't undo this switch. Its rollback puts an older image back under the *same* name; a new name in
`compose.yaml` counts as "nothing changed", and it ends with "no previous version to go back to". So, in this order:

1. **The script learns both backends.** Backup and restore look which backend the container has. It compares the running
   image with the one named in compose, so a changed name is an update, and it keeps the running image as the version to go
   back to. It stops the old backend and only then makes the backup that counts, so nothing is lost up to there. If the hub
   doesn't get healthy (the backend, and the frontend that leads to it), the old images and the database from just before come
   back by themselves. What the new version left is kept for a week as `db-backups/undone-….gz`.
   This is tested with real containers in both directions, including a Go image that never gets healthy.
   - **An update that was cut off** (a power cut) is finished or undone by the next run. A file in `db-backups`, named after the
     step, says how far it had come. A new version that turns out healthy stays, with everything entered since. If it isn't,
     or if the undoing itself was cut off, the update is undone, after the database was copied. So after a cut the script comes
     first: starting the hub or changing an image name by hand before it can lead it astray.
   - **If undoing fails,** the backend stays stopped and later runs refuse until someone has put the backup back by hand
     (`UNDO-FAILED.txt`). A hub that is down is better than one on a database that may be wrong. This is the one case in which the
     family is locked out until someone acts.
   - **A night without news** also starts a hub that is stopped. Who stops it on purpose switches the nightly task off.
2. **The healthcheck in compose works with both:** `hub healthcheck`, else the Python line. So the rolled-back Python backend
   is seen as healthy. With an older compose file the script asks the backend itself and says that the line doesn't fit.
3. **The switch is one line,** the image name. Going back by hand is the same line.

Andreas copies the script first, then takes over the healthcheck and `GOMEMLIMIT=64MiB` while still on Python, and changes the name
last. `README_DOCKER.md` describes the steps, going back, and the new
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
- How the script finds the image named in compose on the NAS's older `docker-compose`: it reads it from `compose config`, which
  both versions print alike.
