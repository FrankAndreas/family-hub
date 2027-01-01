# family-hub

The family's front door: one start page with a tile per app, and one family login that every family app accepts.
Self-hosted on a NAS next to the apps (family-budget-dashboard, family-chore, family-job-tracking, meal-planer, family-survey, ...),
same stack and look. German by default, English per person.

- **People in one place**: name, e-mail address, PIN, parent or child, colour. Parents add family members and set PINs
  here only; each app keeps just its own details about a person. Someone who left for good is first made inactive,
  then deleted: their PIN, address and devices leave the hub, and the name is free again. One-time links (and the
  addresses they went to) are deleted an hour after they expired.
- **At home** (`*.local.<domain>`): pick your name, type your PIN. The login cookie is set for `local.<domain>`, so
  every app at home gets it. Switching apps never asks again; logging out logs out of all apps. A login lasts while
  it is used: opening the hub renews it for 30 days, so only a month without opening the hub ends it.
- **From outside** (`*.<domain>` through the Cloudflare Tunnel): Cloudflare Access is the login (e-mail code or
  Google). The hub and the apps know the person by e-mail address. There is no PIN login outside, and the home cookie
  counts for nothing there.
- **Wrong PINs**: 5 in a row lock the person for 15 minutes, doubling up to a day. A browser the person logged in with
  before isn't locked by wrong PINs from other devices, so nobody at home can lock a parent out; its own wrong PINs
  count against it alone, and after 5 it is a device like any other.
- **Own PIN only**: each parent changes their own PIN and details and the children's; never another parent's. A
  forgotten PIN is reset with a link to the person's e-mail address, or from the NAS as the last resort. Changing
  one's own address, giving up one's own parent role or deactivating oneself takes one's current PIN (`current_pin` in
  `PATCH /api/people/{id}`), checked and counted like a login, so a browser left logged in isn't enough. An address
  counts only once the link mailed to it was opened, so nobody can hand someone else's address to a family member.
  Nor can a parent take an app away from another parent who has used it: not untick them, delete the app or change its
  key. Someone who never used an app loses nothing, so they can be unticked and a key typed wrong corrected. The app
  settings show when each person last used an app (to the hour; forgotten when the key changes or they are unticked).
- **Managing happens at home**: people, PINs and apps can't be changed from outside, so a mailbox someone broke into
  (past Cloudflare Access) can't take over the family's accounts.
- **Start page**: at home every app, linking to its home address; outside only the apps with an outside address. An
  app without a tunnel route is home-only, and its address never leaves the house.
- **The wall** (`/wall`): the screen on the wall, without a login and at home only. In turn today's and tomorrow's
  events from family-planner, today's open chores (family-chore) and the menu (family-meal-planner), clock and weather (Open-Meteo, asked by the hub with the place rounded to ~1 km), and
  photos from a NAS folder, scaled down by the hub. A tap holds a screen; at night it's dimmed or black.

Design: [docs/superpowers/specs/2026-10-29-family-hub-design.md](docs/superpowers/specs/2026-10-29-family-hub-design.md).
Running it on the NAS: [README_DOCKER.md](README_DOCKER.md).

## For apps: using the family login

An app that switches to the hub drops its own PINs and asks the hub who is logged in, with `GET <hub>/api/session`.
A Python app does this with the client package in [client/](client/README.md) (asking, the cache, the rules for logins
from outside, and a fake hub for its tests that family-hub's tests keep in step with the hub); a Go app with the Go
module in [go/](go/README.md), which also has the apps' picture processing:

- **A request from outside** carries `Cf-Connecting-Ip` (Cloudflare sets it on everything through the tunnel). The app
  passes on that header and `Cf-Access-Jwt-Assertion`, **and never a `hub_session` cookie**: one arriving from outside
  can only be a stolen home login. The hub checks Cloudflare's token against Cloudflare's keys and the Access
  applications in its `CF_AUDIENCE` (or only the app's own application, when its tile names one), so the app needs no
  Cloudflare settings of its own; with `Cf-Connecting-Ip` it ignores any hub token.
- **A request at home** (no `Cf-Connecting-Ip`) carries the hub's cookie `hub_session` (set for `local.<domain>`). The
  app passes it on as `Authorization: Bearer <hub_session>`.
- Neither header nor cookie belongs in an app's logs: each is a login to the hub, a parent's with full rights.

The answer is `{"valid": true, "person": {"id", "name", "role", "color", "language"}, "renew": false}` or
`{"valid": false, "person": null}`, with `"email"` in `person` only for an app allowed to see addresses (below). Cache
it for a minute or so. The answers' exact form is in
`backend/app/schemas.py` (`SessionOut`, `AppPerson`), and in the backend's OpenAPI document (`/openapi.json` on the
backend itself; nginx doesn't pass it on).

**Access per app.** In Einstellungen → Apps, an app that uses the family login gets a key (e.g. `budget`) and the
people who may use it; only they see its tile. The app asks `GET <hub>/api/session?app=<key>`: the answer adds
`"access": true|false`. `valid` stays about the login, so the app tells "not logged in" (send to the hub) from "no
access" (say so; sending them to the hub would bring them straight back, again and again).

**The app's people.** `GET <hub>/api/apps/<key>/people`, asked with the same login as `/api/session`, lists the active
people with access: `[{"id", "name", "role", "color", "language"}]`. An app whose tile allows it ("may see e-mail
addresses", e.g. the job tracking app) also gets `"email"`: the person's confirmed address or `null`, here and in
`/api/session?app=<key>`; other apps get none, not even the logged-in person's own. 403 when the person asking has no
access, 404 for an unknown key. The app keeps its own copy keyed by `id`, refreshes it now and then, and hides people
who left the list instead of deleting their data, whether they were made inactive or deleted in the hub (a deleted
person's `id` never comes back). Logging out everywhere, a new PIN and deactivating a
person all end a login. The app keeps its own data per person under the hub's `person.id`.

**Apps that take their user from a header.** An app that can't ask the hub itself (Open WebUI) sits behind a gate that
calls `GET <hub>/api/apps/<key>/forward-auth` on every request (Caddy `forward_auth`, which passes on the original
headers and `X-Forwarded-Method`/`-Uri`). The answer is `200` with `X-Hub-User` (`person-<id>@<cookie domain>`, stable)
and `X-Hub-Name`; `401` not logged in, `403` no access, `404` unknown key. The gate hands any other answer to the
browser as is. Logins are read as for `/api/session`, except that **the `Authorization` header is ignored**: it is the
app's own. A page load (GET, `Accept: text/html`, no `Upgrade`) at home with no login, or one in its last week, gets a
`302` to `<hub>/?next=<the app's page>` instead (`HUB_PUBLIC_URL` must be set); the second kind sets
`__Host-hub_renew_tried` (`hub_renew_tried` over plain http) for a day so the detour happens once. From outside there
is never a redirect, Cloudflare Access does the login there.

The hub's tokens are EdDSA JWTs (`iss` `family-hub`, `sub` the person's id). The hub renews a login in use by
setting the cookie again with a later `exp` (same `jti`), so an app reads the cookie on every request rather than
keeping a copy. A login in use doesn't run out, also for someone who only ever opens an app: in a hub login's last week
`/api/session` answers `"renew": true`, and the app sends the browser once to `https://home.local.<domain>/?next=<the
page's address>` (at most once a day, in case the renewal doesn't take). A logged-in person is sent straight back, with
the login renewed. An app may also check their signature
itself with the public key at `<hub>/.well-known/jwks.json`; asking `/api/session` is still what honours a logout.

Apps only read from the hub. Every change (POST, PUT, PATCH, DELETE) needs the header `X-Requested-With: hub`, which
the hub's own pages send: another page on the family's domain can make a browser send the login cookie, but not this
header.

Log out: send the person to `https://home.local.<domain>/logout?next=<the app's address>`. The hub ends that login
(for the hub and every app; `/api/session` says so within the app's cache time) and shows the login, which leads back
to the app. An app doesn't clear the cookie itself. From outside the login is Cloudflare Access's: send the person to
the app's own `/cdn-cgi/access/logout`, which ends it for every family app (Cloudflare stops taking the old one within
half a minute). The hub's `/logout` does the same for anyone who reaches it from outside.

Tell the two kinds of login apart by where the request came from (`Cf-Connecting-Ip`), never by the token's text. A
request at home with a Cloudflare token (as its cookie, Bearer or `Cf-Access-Jwt-Assertion`) is not logged in; a request from outside without
`Cf-Access-Jwt-Assertion` neither. A "not logged in" from outside may only be a wrong `CF_AUDIENCE` or Cloudflare's
keys out of reach: don't cache it, so it ends as soon as that is fixed. A 401 from outside stays on the page with the
error instead of going to the hub's home address, which is out of reach there (Cloudflare asks for its e-mail code by
itself).

Managing the hub (people, PINs, apps) needs a second cookie, `__Host-hub_manage` (`hub_manage` over plain http), that
only the hub's own address gets and only it can set: a `hub_session` an app passes on or leaks logs into the apps, but
manages nothing.

Not logged in: send the person to `https://home.local.<domain>/?next=<the app's address>`. After the login the hub
sends them back, if the address belongs to an app on its start page; someone still logged in goes back at once.


### The look (family-hub-theme)

The apps that log in through the hub share one look from the package in [theme/](theme/README.md): colours and shapes
by role, one set of values per theme. Each person picks their theme in the hub (`PATCH /api/me {"theme"}`, like the
language); the hub sends it with the person (`theme` in `/api/session` and `/api/apps/<key>/people`,
`HubPerson.theme` in the client). An app returns it with its own who-am-I answer and calls `applyTheme` with it.
Install: `https://github.com/FrankAndreas/family-hub/releases/download/theme-v<version>/family-hub-theme-<version>.tgz`.

## Development

The backend is Go (`backend/`), the shared Go module for the apps is `go/`; Go runs in a Docker container
(`scripts/go-dev.sh`), nothing is installed on the host.

```bash
GO_DIR=backend scripts/go-dev.sh go test ./...   # backend tests
GO_DIR=backend scripts/go-dev.sh sqlc generate   # after a change in backend/internal/db/queries
scripts/go-dev.sh go test ./...                  # the Go module's tests (go/)
scripts/dev-backend.sh                # API on :8000 (COOKIE_INSECURE=1 for plain http), data in backend/data
cd frontend && npm install && npm run dev   # app on :5173, /api forwarded to :8000
cd e2e && npm install && npm test     # browser tests, against the backend's image (e2e/README.md)
python3 -m venv venv && venv/bin/pip install -r tests/requirements.txt
venv/bin/pytest                       # the Python client (client/) and its fake, against the backend's image
scripts/test-nas-update.sh            # the NAS's update script, with real containers (also from the last Python image)
```

`venv/bin/pytest` builds the backend's image from `backend/` unless `HUB_IMAGE` names one.

The repository is public: tests and docs use invented people and placeholders (`<domain>`, `<NAS_IP>`, `<team>`).

## Pre-commit checks

`.githooks/pre-commit` runs the fast checks CI runs (lint, types) for the parts a commit touches. `npm install` in `frontend/` enables it; or once per clone: `git config core.hooksPath .githooks`. Skip once with `git commit --no-verify`.

## License

MIT, see [LICENSE](LICENSE).
