# Hub backend in Go — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go backend for family-hub that replaces the Python one with people, PINs and app access unchanged, and the seven other repositories testing against the hub's published image.

**Architecture:** `backend-go/` next to the untouched Python backend: Huma on `net/http`, sqlc over SQLite. `auth` knows tokens, cookies and who is asking; `pins`, `links`, `mailer` and `cloudflare` serve it; `family` holds the rules for people and tiles; `wall` the screen on the wall; `api` only routes. Wall photos use the shared module's `pictures`, extended first.

**Tech Stack:** Go (`go 1.26.10` in go.mod, image `golang:1.27.5-trixie`), Huma v2.41.0, sqlc v1.31.1, mattn/go-sqlite3 v1.14.55, govips v2.20.0, `golang.org/x/crypto/bcrypt`, `github.com/golang-jwt/jwt/v5`, `log/slog`, standard `testing`.

**Spec:** `docs/superpowers/specs/2026-12-16-go-backend-design.md`

## Global Constraints

- The Python backend (`backend/`, `tests/`) isn't changed before Task 14. It is the reference: where this plan and the Python code disagree on behaviour, Python wins, except for the spec's "Deliberate differences".
- No new features, no schema change. Schema version `0010`; any other version is refused.
- "Inventory" means `~/work/family-inventory/backend/` on main; "trial tools" means `git show 9f96093:<path>` there.
- Tokens: `EdDSA` only for the hub's, `RS256` only for Cloudflare's. Any doubt about a login means "not logged in".
- Home or outside is told only by the header `Cf-Connecting-Ip`.
- Cookies are read only through `auth.Cookie(r, name)`: of two with one name the last counts.
- Guards run before the body is validated, in this order: app header (`403 csrf`), home only, login, manage cookie, parent.
- Errors: `{"detail": "<code>"}` or `{"detail": {"code": …, <params>}}`; validation answers 422 and never repeats what was sent.
- Logs never hold a PIN (except the line with `INITIAL PIN`), token, cookie, link or e-mail address.
- One database connection: inside `db.InTx` use only the `tx`; never run bcrypt, decode pictures, read folders or call another server there.
- Stored times: `YYYY-MM-DD HH:MM:SS.ffffff` (naive UTC); booleans 0/1; roles by name.
- Names and addresses are compared with `pytext.Casefold`, names stripped first with `pytext.Strip`.
- The Python tests hold the expected values: "port `tests/test_x.py`" means every test of that file with the same assertions, named `test_foo_bar` → `TestFooBar`.
- Go commands run through `scripts/go-dev.sh` (for the backend `GO_DIR=backend-go scripts/go-dev.sh`); nothing is installed on the host.
- Test data is invented: the repositories are public. Check `df -h /home` before building images.
- PR titles and commits follow Conventional Commits, with the session's trailers. Merging, the NAS and package visibility are Andreas's.

## Review Focus

1. **A signing key cut off by a power failure** (empty or half a file): the start stops and names the file; the key is never replaced. → Task 3
2. **Someone logs in while every app asks `/api/session`**: those answers don't wait for bcrypt. → Task 5
3. **A name with "ß", an umlaut, an emoji or spaces around it** on the login screen and at the gate: the same person as today. → Tasks 4, 5
4. **The planner or Open-Meteo hangs**: the wall waits at most 5 s per call, and logins don't wait at all. → Task 9
5. **A giant or damaged file in the photo folder**: that one photo is a 404, the others show. → Task 9

## Files

| Where | What |
|---|---|
| `go/pictures/fit.go` | a picture file into a box, for the wall |
| `backend-go/cmd/hub` | `serve`, `healthcheck`, `backup`, `restore`, `reset-pin`, `confirm-email` |
| `internal/{apierr,opt,pytext,db}` | taken from the inventory, adapted |
| `internal/config`, `internal/keys` | settings; the signing key and the JWKS |
| `internal/auth`, `internal/cloudflare` | tokens, cookies, who is asking; logins from outside |
| `internal/pins` | checking PINs, locks, known browsers |
| `internal/links`, `internal/mailer` | one-time links (reset, confirm); mails |
| `internal/family` | rules for people, addresses, tiles and app use |
| `internal/wall` | settings, weather, events, photos |
| `internal/api`, `internal/apitest` | routes, guards and JSON types; the tests' world |

---

# PR 1: the shared module

Branch `feat/go-pictures-fit` from main.

### Task 1: A picture file into a box

**Files:**
- Create: `go/pictures/fit.go`, `go/pictures/fit_test.go`, `go/pictures/testdata/p3.jpg` (a small JPEG with a Display P3 profile)
- Modify: `go/README.md`

**Interfaces:**
- Produces:

```go
type FitOptions struct {
	Formats       []Format
	MaxPixels     int64
	Width, Height int // the box; smaller pictures keep their size
	Quality       int
}
// Fit reads the picture at path and returns it as a JPEG: upright, inside the box, without metadata but with its
// colour profile. ErrUnreadable as for Process.
func Fit(ctx context.Context, path string, o FitOptions) ([]byte, error)
```

- [ ] **Step 1: failing tests**, with the box 1920 × 1440, quality 80, `MaxPixels 178_956_970`, formats JPEG, PNG, WebP, HEIC:
  - `TestFitTurnsShrinksAndDropsMetadata`: `jpeg_3000x1000_orientation6_gps.jpg` → 480×1440 (± 1), no `Exif` bytes.
  - `TestFitNeverEnlarges`: `jpeg_800x600.jpg` → 800×600.
  - `TestFitKeepsTheColourProfile`: `p3.jpg` → the output's ICC profile equals the input's.
  - `TestFitMakesTransparentWhite`: `transparent.png` → a transparent corner is white (± 3).
  - `TestFitRefuses`: the GIF, `jpeg_800x600.jpg` with `MaxPixels: 479_999`, and a text file named `.jpg` → `ErrUnreadable`; a missing file → an error matching `fs.ErrNotExist`.

  Run `scripts/go-dev.sh go test ./pictures` → FAIL.
- [ ] **Step 2:** Implement with `vips_thumbnail` on the file (it decodes a JPEG at a fraction of its size) and `jpegsave` with `keep` = ICC only. Share the header check, the one-at-a-time slot and `malloc_trim` with `Process`. `Process` doesn't change. Run → PASS; `go vet ./...` clean.
- [ ] **Step 3:** README: a line on `Fit`. Commit `feat(go): fit a picture file into a box`, push, open the PR of the same title. After the merge: tag `go/v0.2.0` on main's merge commit and push the tag.

---

# PR 2: the Go backend

Branch `feat/go-backend` from `docs/go-backend-design`. Until Task 1 is merged, go.mod uses its pushed commit. Paths are in `backend-go/` unless they start with another folder.

### Task 2: Skeleton, settings, database and CI

**Files:**
- Create: `go.mod`, `sqlc.yaml`, `Dockerfile`, `.dockerignore`, `cmd/hub/{main,main_test}.go`, `internal/{apierr,opt,pytext}/*`, `internal/config/{config,config_test}.go`, `internal/db/{db,backup,restore,time}.go` with tests, `internal/db/{create_0010,schema_0010}.sql`, `internal/api/{api,health_test}.go`, `scripts/dump-schema.sh`
- Modify: `scripts/go-dev.sh` (folder from `GO_DIR`, default `go`), `go/dev.Dockerfile` (sqlc, as in the inventory's), `.github/workflows/pr-checks.yml`, `.github/dependabot.yml`

**Interfaces:**
- Produces: module `github.com/frankandreas/family-hub/backend`.
  - `config.Settings` with the fields of Python's `Settings` (`DatabaseURL`, `DataDir`, `DefaultLanguage`, `InitialAdminPIN`, `CookieDomain`, `CookieSecure`, `CFTeamDomain`, `CFAudience []string`, `ResendAPIKey`, `MailFrom`, `HubPublicURL`, `MailOutbox`, `PlannerURL`, `PhotoDir`, `WallHosts []string`), `config.FromEnv(getenv func(string) string) (Settings, error)`, `(Settings).MailConfigured() bool`, `(Settings).LogSummary()`, `config.Themes`, `config.DefaultTheme`.
  - `db.Open(url) (*sql.DB, error)`, `db.Setup(*sql.DB) error`, `db.InTx(ctx, *sql.DB, func(*q.Queries) error) error`, `db.Backup(url, dest string, out io.Writer) error`, `db.Restore(url, src string, in io.Reader) error`, `db.Time`, `db.NullTime`.
  - `pytext.Strip`, `Casefold`, `Len`.
  - `api.Deps` (fields arrive with their tasks; `DB *sql.DB`, `Settings config.Settings`, `Now func() time.Time` here), `api.New(Deps) http.Handler`.

- [ ] **Step 1:** Scripts and images from the inventory and the trial tools with `inventory` → `hub`. `dump-schema.sh` writes both SQL files from Alembic head `0010`; commit them.
- [ ] **Step 2: failing tests.** Port `tests/test_health.py`, `tests/test_migrations.py` (the two about Alembic's own steps and `test_migration_matches_models` are exceptions, Task 10) and the settings tests of `tests/test_startup.py`. Add:
  - the inventory's database tests for version, formats and backup, with `0010` accepted, `0009` and `0011` refused by name;
  - `TestRestorePutsABackupBack`: back up, change a name, restore from a reader → the old name; the file keeps its inode;
  - `TestRestoreRefusesWhatIsNoDatabase`: half a backup → an error, and the database is as before;
  - `TestCasefoldAsPython`: every code point against `testdata/casefold.json`, written by a small committed Python script;
  - `TestUnknownPathsAndMethods`: `GET /nope` → 404 `{"detail":"Not Found"}`; `PUT /health` → 405 `{"detail":"Method Not Allowed"}`.

  Run `GO_DIR=backend-go scripts/go-dev.sh go test ./...` → FAIL.
- [ ] **Step 3:** Implement. `Restore` checks the file (`SQLite format 3`, `PRAGMA quick_check`, table `alembic_version`) before it copies with SQLite's online-backup API. `serve` stops as the inventory's (8 s). Run → PASS.
- [ ] **Step 4:** `docker build backend-go` succeeds and `hub healthcheck` in the running container exits 0. CI job "Go backend tests" as the inventory's, with the check that sqlc's output is up to date. Dependabot `gomod` and `docker` for `/backend-go`.
- [ ] **Step 5:** Commit `feat(go): skeleton, settings, database and CI job`.

### Task 3: Signing key, tokens and cookies

**Files:**
- Create: `internal/keys/{keys,keys_test}.go`, `internal/auth/{tokens,cookies}.go` with tests, `internal/auth/testdata/` (a key, tokens and the JWKS made by the Python backend, with the script that makes them)

**Interfaces:**
- Produces:

```go
func keys.Load(dir string) (*keys.Key, error) // made when the file is missing
type keys.Key struct { Private ed25519.PrivateKey; ID string }
func (k *Key) JWKS() map[string]any

type auth.Claims struct { Subject, Type, JTI, SID string; Version int64; Expires time.Time }
func auth.NewTokens(k *keys.Key, now func() time.Time) *auth.Tokens
func (t *Tokens) Issue(personID, version int64, jti string) (session, manage string, err error) // jti "": a new one
func (t *Tokens) Claims(token, typ string) (auth.Claims, bool)
func auth.Cookie(r *http.Request, name string) string
type auth.Cookies struct { Domain string; Secure bool }
func (c Cookies) Session(token string) *http.Cookie // and Manage, Device, RenewMarker, Clear() []*http.Cookie
```

- [ ] **Step 1: failing tests.** Port from `tests/test_tokens.py` all but `test_jwks_verifies_a_hub_token` and `test_old_token_without_jti_is_invalid` (Task 4: they need routes). Add:
  - `TestPythonsKeyAndTokens`: the stored key gives the stored `kid` and JWKS, and the stored session and manage tokens are valid with equal claims (clock set to their day);
  - `TestTokensAreRefused`: `alg` `none` and `HS256` (signed with the public key), another issuer, a missing `exp`, an expired one, another key, `sub` as a number → no claims;
  - `TestABrokenKeyFileStopsTheStart`: an empty file, half a PEM, an RSA key → an error naming `signing-key.pem`, and the file's bytes are unchanged;
  - `TestTheLastOfTwoCookiesCounts`: `Cookie: hub_session=a; hub_session=b`, and the same as two headers → `b`;
  - `TestCookiesAsPython`: each cookie's attributes equal those in Python's recorded `Set-Cookie` lines, with and without `Domain` and `Secure`.

  Run → FAIL.
- [ ] **Step 2:** Implement. A new key is written to a temporary file (0600), synced, then linked to its name, so half a key can't appear. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): signing key, tokens and cookies as in Python`.

### Task 4: Who is asking

**Files:**
- Create: `internal/cloudflare/{cloudflare,cloudflare_test}.go`, `internal/auth/{auth,guards}.go`, `internal/db/queries/{people,logins}.sql`, `internal/family/seed.go`, `internal/api/{login,schemas}.go`, `internal/apitest/apitest.go`

**Interfaces:**
- Consumes: Tasks 2, 3.
- Produces:

```go
func cloudflare.New(team string, audiences []string, now func() time.Time) *cloudflare.Client // field Fetch replaceable in tests
func (c *Client) Email(ctx context.Context, token, audience string) (string, bool) // audience "": any of the hub's

func (a *Auth) PersonForToken(ctx context.Context, token string) (q.Person, bool)
func (a *Auth) Person(r *http.Request, audience string) (q.Person, bool) // outside Cloudflare, at home the cookie
func (a *Auth) Renew(r *http.Request, w http.Header, p q.Person)   // and Reissue
func (a *Auth) EndLogin(ctx context.Context, token string) error
func auth.Outside(r *http.Request) bool
// Guards, used as middlewares of the operations: RequireHome, RequirePerson, RequireManager, RequireParent
func auth.Viewer(ctx context.Context) q.Person

func family.SeedAdmin(ctx, conn, pin string) (initialPIN string, created bool, err error)
```
  `apitest.New(t, env map[string]string) *World`: a fresh hub with the parent `Admin`, PIN `1234`; `World.Device()` is another browser with its own cookies and `Login`, `Get`, `Call`; `AddPerson`, `AddTile`, `CloudflareToken`, `Outside`, `Mails`, `SetNow`, `Logs`. PIN hashes in it use bcrypt's cost 4.

- [ ] **Step 1: failing tests.** Port `tests/test_cloudflare.py`, the rest of `test_tokens.py` and `test_startup.py`, and from `test_login.py` those about `/api/me`, `/api/config`, `/api/people/public`, the app header and renewing. Add:
  - `TestGuardsComeBeforeTheBody`: for every changing route, a broken body without the app header → 403 `csrf`; without a login → 401; as a child → 403 `parents_only`; only as a parent → 422. The route list is read from the API, so a new route can't be missed;
  - `TestEveryRouteSaysWhoMayUseIt`: each operation has a guard or is in a written list of open routes;
  - `TestCloudflareKeysAreFetchedOnceAMinuteAtMost` with 20 requests at once → one fetch, and a hub login at home is answered meanwhile;
  - `TestAWrongAlgorithmFromOutside`: an `HS256` token signed with Cloudflare's public key → 401.

  Run → FAIL.
- [ ] **Step 2:** Implement `cloudflare.py`, the rest of `auth.py`, `seed.py` and these routes. Cloudflare's keys are fetched outside any database work. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): who is asking, at home and from outside`.

### Task 5: PINs, login and logout

**Files:**
- Create: `internal/pins/{pins,pins_test}.go`, `internal/db/queries/devices.sql`
- Modify: `internal/api/login.go`

**Interfaces:**
- Produces:

```go
func pins.New(conn *sql.DB, now func() time.Time, cost int) *pins.Pins // cost 12 in production
func (p *Pins) Hash(pin string) (string, error)
// Check returns the person as stored after the check; a refusal is `wrong` or 429 "locked" with "minutes".
func (p *Pins) Check(ctx context.Context, personID int64, pin, device string, wrong error) (q.Person, error)
func (p *Pins) Authenticate(ctx context.Context, name, pin, device string) (q.Person, error)
func (p *Pins) RememberDevice(ctx context.Context, personID int64, secret string) (kept string, err error)
func pins.SetNew(ctx context.Context, tx *q.Queries, personID int64, hash string) error // ends logins, lifts a lock
```

- [ ] **Step 1: failing tests.** Port `tests/test_pin_locks.py`, `tests/test_logout.py`, the rest of `test_login.py`, and from `test_managing.py` those that need no people routes. Add:
  - `TestAPINChangedDuringTheCheckMakesItFail`: the PIN is replaced while the old one is being hashed (hook in the package) → 401, no counter changes, no cookie;
  - `TestLoginsDontHoldUpSessions`: with a check held in that hook, `GET /api/me` in another browser answers within 1 s;
  - `TestNamesOnTheLoginScreen`: "Weiß" logs in as "WEISS" and " weiß "; "Zoë 🌸" as "zoë 🌸";
  - `TestAPythonHashIsAccepted`: a stored `$2b$12$` hash of `1234`.

  Run with `-race` → FAIL.
- [ ] **Step 2:** Implement `Check`: hold the person's lock (in memory); read person and browser; if locked, 429; run bcrypt outside any transaction; then in one transaction read the person again, and if `pin_hash` differs from the one checked return `wrong` without counting, else store the counters as `pins.check_pin` does. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): PIN login with its locks, logout`.

### Task 6: Links, mails and the people

**Files:**
- Create: `internal/links/{links,links_test}.go`, `internal/mailer/{mailer,mailer_test}.go`, `internal/family/{people,addresses,pinreset}.go`, `internal/db/queries/links.sql`, `internal/api/people.go`
- Modify: `cmd/hub/main.go` (`reset-pin`, `confirm-email`), `internal/api/login.go`

**Interfaces:**
- Produces:

```go
type links.Kind int // links.PINReset (30 min, "reset-pin"), links.EmailConfirm (24 h, "confirm-email"); 3 an hour each
func (l *Links) Create(ctx, tx *q.Queries, k Kind, personID int64, email string) (url string, err error)
func (l *Links) CreateLimited(ctx, k Kind, personID int64, email string) (url string, ok bool, err error)
func (l *Links) Claim(ctx, k Kind, token string) (links.Claimed, bool, error) // Claimed{PersonID int64; Email string}
func (l *Links) EndOpen(ctx, tx *q.Queries, k Kind, personID int64) error
func (l *Links) HasOpen(ctx, k Kind, personID int64) (bool, error)
func (l *Links) DropExpired(ctx, tx *q.Queries) error
func mailer.New(s config.Settings) *mailer.Mailer // field Send replaceable in tests
func (m *Mailer) SendLink(to, subject, text, link, kind string) // returns at once
func (m *Mailer) Wait(ctx context.Context) bool
```

- [ ] **Step 1: failing tests.** Port `tests/test_addresses.py`, `test_pin_reset.py`, `test_mailer.py`, `test_people.py` and the rest of `test_managing.py`. Add:
  - `TestAStopWaitsForTheMail`: `serve` stopped while a mail is being sent → the mail is sent before the process ends;
  - `TestTheCommandsBesideARunningServer`: `hub reset-pin Admin` on the database of a running server prints a link that works there;
  - `TestNullAndMissingInAPatch`: for each field of `PersonPatch` and `MePatch`, `null` and "not sent" do what Python does (the expected table is recorded from Python).

  Run with `-race` → FAIL.
- [ ] **Step 2:** Implement `links.py`, `mailer.py`, `addresses.py`, `pin_reset.py`, `people_api.py` and both commands. The mails' texts are copied exactly; the commands print the same sentences, with `Usage: hub reset-pin <name>`. The "last parent" check and the change run in one transaction. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): people, addresses, forgotten PINs and mails`.

### Task 7: Tiles, sessions for the apps, and the gate

**Files:**
- Create: `internal/family/{tiles,use}.go`, `internal/db/queries/tiles.sql`, `internal/api/{tiles,session,apps,gate}.go`, `internal/api/fakes_test.go`

**Interfaces:**
- Consumes: Tasks 4–6, the shared module's `hub/fakehub`.
- Produces: the routes of `tiles_api.py`, `session_api.py`, `apps_api.py`, `forward_auth.py`; `family.NoteUse(ctx, conn, tileID, personID, now) error`.

- [ ] **Step 1: failing tests.** Port `tests/test_tiles.py`, `test_app_usage.py`, `test_apps.py`, `test_session.py`, `test_forward_auth.py`. Add:
  - `TestTheGoFakeAnswersAsTheHub`: the cases of `test_client.py::test_the_fake_answers_as_the_hub` against this hub and `fakehub` (the Python fake is tied to the Go fake by the golden file);
  - `TestTheGateSendsLatin1`: read the raw bytes from the connection: `Jürg` arrives as `J\xfcrg`;
  - `TestAskingAgainWritesNothing`: the second `/api/session?app=budget` within the hour leaves SQLite's `data_version`, seen from a second connection, unchanged;
  - `TestNullAndMissingInATilePatch`, as in Task 6.

  Run → FAIL.
- [ ] **Step 2:** Implement. Keep `note_use` before the access check, as in Python. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): tiles, sessions for the apps and the gate`.

### Task 8: The wall's settings and guard

**Files:**
- Create: `internal/wall/settings.go`, `internal/db/queries/wall.sql`, `internal/api/wall.go`

**Interfaces:**
- Produces: `wall.Settings`, `wall.Load(ctx, conn) (wall.Settings, error)` (the defaults without a row, never stored by reading), `wall.Save(ctx, conn, wall.Settings) error`; the guard `RequireWall` (home, then `WALL_HOSTS` → 400 `bad_host`).

- [ ] **Step 1: failing tests.** Port `tests/test_wall_settings.py` and `tests/test_wall_guards.py`. Run → FAIL.
- [ ] **Step 2:** Implement. Coordinates are rounded to two decimals as Python's `round` does: add `TestRoundingAsPython` with `47.375`, `8.545`, `-0.005` and the values Python gives. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): the wall's settings and guard`.

### Task 9: The wall's weather, calendar and photos

**Files:**
- Create: `internal/wall/{weather,events,photos}.go` with tests
- Modify: `internal/api/wall.go`, `cmd/hub/main.go` (`pictures.Start()`)

**Interfaces:**
- Consumes: `pictures.Fit` (Task 1), `wall.Load` (Task 8).
- Produces: `wall.NewWeather`, `(*Weather).Now(ctx, lat, lon float64) (any, bool)`; `wall.NewEvents(plannerURL string)`, `(*Events).Days(ctx) (any, bool)`; `wall.NewPhotos(photoDir, dataDir string)`, `(*Photos).IDs(ctx) ([]string, bool)`, `(*Photos).Scaled(ctx, id string) (path string, ok bool)`.

- [ ] **Step 1: failing tests.** Port `tests/test_wall_weather.py`, `test_wall_events.py`, `test_wall_photos.py` (the one that watches Pillow's `draft` is an exception). Add:
  - `TestAHangingPlannerHoldsUpNobody`: a planner that never answers → 404 `no_events` within 11 s, while `/api/me` answers at once;
  - `TestOneBadFileLeavesTheOthers`: `png_bomb.png`, half a JPEG, a folder named `x.jpg` and a good photo → three 404s and one 200; each bad file is logged once;
  - `TestPythonsCacheIsUsed`: a file `data/photo-cache/<key>.jpg` with the key Python computes for a photo is served without decoding;
  - `TestNumbersFromOpenMeteoStayAsTheyAre`: `3.0`, `-1` and `null` in the answer are equal in value in ours.

  Run → FAIL.
- [ ] **Step 2:** Implement. Cache key: SHA-256 of `<relative path>|<size>|<mtime in ns>`. Photos by suffix (any case): jpg, jpeg, png, webp, heic, heif. Photo answers keep `Cache-Control: public, max-age=86400`. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): the wall's weather, calendar and photos`.

### Task 10: Proof against Python

**Files:**
- Create: `scripts/{test-parity,contract-check,measure-memory}.sh`, `scripts/contract_session.py`, `backend-go/parity-exceptions.txt`, `e2e/fake-planner.mjs`, `e2e/photos/{one.jpg,sub/two.jpg}`
- Modify: `e2e/playwright.config.ts`, `e2e/README.md`, `.github/workflows/pr-checks.yml`

**Interfaces:**
- Consumes: the trial tools of the same names.

- [ ] **Step 1:** `test-parity.sh`. Exceptions, each with its reason: `test_migration_matches_models`, `test_migration_logs_everyone_out`, `test_a_failing_migration_leaves_nothing_behind` (Alembic's steps), the `draft` test (Pillow), and those of `test_client.py` that test only the Python client. Run → `parity ok: 222 Python tests`.
- [ ] **Step 2:** `contract_session.py`: every route as two parents, a child, an outside visitor, an app at home and outside, and the gate. Every refusal code in the routes. Cookies are compared by attribute, tokens by claims (`jti`, `sid`, `rev` by pattern, `exp` ± 5 s), photos by size ± 1 px and colour profile, 422 by status. A fake Cloudflare runs on `https://localhost:<port>` with a certificate of its own, given to both backends by `SSL_CERT_FILE`; the planner is `fake-planner.mjs`; mails go to `MAIL_OUTBOX`. Open-Meteo isn't called. Run `scripts/contract-check.sh` → no differences beyond the named exceptions.
- [ ] **Step 3: crossing over.** The script stops both and swaps their data folders. Then in each: people, tiles, app access and wall settings read the same; everyone can log in with their PIN; a lock is still on; a login ended before stays ended. Whether an old login is still valid is reported, not required (Andreas, 2026-12-16: logging in again after the switch is fine). Run → no differences.
- [ ] **Step 4:** Browser tests: `E2E_BACKEND=go` runs the runtime image (`E2E_IMAGE`, built unless given) on the host network, with the planner and the photos; the default stays Python with `serve.py`. CI runs both as a matrix. Run both locally → all pass.
- [ ] **Step 5:** `measure-memory.sh` → note both values in the PR.
- [ ] **Step 6:** Commit `test(go): parity, contract check, crossing over and browser tests against both backends`.

### Task 11: The switch: image, update script and instructions

**Files:**
- Create: `scripts/test-nas-update.sh`
- Modify: `scripts/nas-update.sh`, `docker-compose.yml`, `.github/workflows/ci-cd.yml`, `README.md`, `README_DOCKER.md`, `deploy/` where it names a Python command

**Interfaces:**
- Produces: in `nas-update.sh`: `wanted_image <service>` (the image in the compose file, read from `compose config`), `backend_sh` as in the inventory's script.

- [ ] **Step 1: failing test.** `test-nas-update.sh` works in a temporary folder with a compose project of its own, local image names and `HEALTH_TIMEOUT` lowered, and removes both at the end. Cases, each checking the running image, the data and the exit code:
  1. Python → Go by changing the image name, without `--force` → Go healthy, a person added before is there, exit 0;
  2. Python → a Go image that never gets healthy and renames a person at its start → Python healthy again, the old name back, exit 1;
  3. Go → Python by the name → Python healthy, exit 0;
  4. Go → a broken Go image under the same name → the previous Go image healthy, exit 1;
  5. nothing new → no restart, exit 0;
  6. a backup cut off → no update, the old backend still runs, exit 1.

  Run → cases 1 to 3 FAIL with today's script.
- [ ] **Step 2:** The script: `needs_update` compares the container's image with `wanted_image`; `:previous` and the rollback use the wanted name. Backup and restore run through `sh` in the container: `hub backup -` and `hub restore -` where there is a `hub`, else the Python code as now. One-off containers use `--entrypoint sh`. `wanted_image` must work with `docker-compose` 1.x and `docker compose`: test it on recorded output of both.
- [ ] **Step 3:** Compose: the healthcheck for both backends, and `GOMEMLIMIT=64MiB`. The image line stays Python's, with a comment on the other name.

```yaml
      # "hub healthcheck" in the Go image, the Python line in the other one
      test: [ "CMD-SHELL", "hub healthcheck 2>/dev/null || python3 -c 'import urllib.request; urllib.request.urlopen(\"http://localhost:8000/health\")' 2>/dev/null || exit 1" ]
```

  Run `scripts/test-nas-update.sh` → all six pass. Run it in CI as a job of its own.
- [ ] **Step 4:** CI publishes `ghcr.io/frankandreas/family-hub/backend-go` (a third entry of the matrix).
- [ ] **Step 5:** `README_DOCKER.md`, "Trying the Go backend", in this order: make the package public; copy `nas-update.sh`; take over the healthcheck and `GOMEMLIMIT` lines and run the script once, still with Python; change the image name and run it again; check a login, an app, the chat and the wall; going back is the old name. The commands for a lost PIN are shown for both backends.
- [ ] **Step 6:** Commit `feat: the update script switches between both backends and undoes a failed switch`.

### Task 12: Security review and PR

- [ ] **Step 1:** Switch go.mod to `go/v0.2.0`. If Task 1 isn't merged, say so in the PR and leave it a draft.
- [ ] **Step 2:** Security review of the whole branch against the spec's "Logins: what must match exactly" and anti-goals, beside the general review. Each finding is fixed or answered in writing.
- [ ] **Step 3:** All checks locally: Go tests with `-race`, parity, contract check, both browser runs, `test-nas-update.sh`, the smoke tests in `deploy/`. Add further deliberate differences to the spec.
- [ ] **Step 4:** Push, open the PR `feat: Go backend next to the Python one`, with what Andreas does next.

---

# PR 3: Go under the plain name (only when Andreas says so)

### Task 13: Publish Go as `backend`, then the seven repositories

- [ ] **Step 1:** In family-hub: the CI matrix publishes `backend-go/` as both `…/backend` and `…/backend-go`, and Python no longer. `docker-compose.yml` builds from `backend-go`. `README_DOCKER.md` names the last Python image's `sha-…` tag (`gh run` of the last main build) as the way back. PR `feat!: the backend image is the Go backend`. Installations that follow `:latest` get Go with it: Andreas merges only after his NAS runs the script from Task 11.
- [ ] **Step 2:** After that image is published, one PR in each of `family-budget-dashboard`, `family-chore`, `family-inventory`, `family-planner`, `family-survey`, `fitness-tracker`, `meal-planer`: `test: the browser tests run the hub's image`. In `e2e/playwright.config.ts` only the hub's command changes; its port, environment and data folder stay:

```ts
const hubImage = process.env.HUB_IMAGE || 'ghcr.io/frankandreas/family-hub/backend:latest';
// command:
`docker rm -f ${hubContainer} >/dev/null 2>&1; rm -rf "${hubData}" && mkdir -p "${hubData}" && exec docker run --rm `
    + `--name ${hubContainer} --network host --user "$(id -u):$(id -g)" -v "${hubData}:${hubData}" `
    + Object.keys(hubEnv).map(name => `-e ${name} `).join('') + `${hubImage} serve --port ${hubPort}`
// and: gracefulShutdown: { signal: 'SIGTERM', timeout: 10_000 }, timeout: 120_000 (the first pull)
```

  `hubContainer` is `<app>-e2e-hub`. The workflow loses the hub checkout and its virtualenv and gets `docker pull` of the image before the tests. `HUB_DIR` and `HUB_PYTHON` go from config, workflow and READMEs, which name `HUB_IMAGE` and `docker pull` for a newer hub.
- [ ] **Step 3:** In each repository: `cd e2e && npm test` → all pass, and `grep -rnE "HUB_PYTHON|HUB_DIR|hub-venv" --exclude-dir=node_modules .` → nothing.

---

# PR 4: family-hub without its Python backend (only after all seven are merged)

### Task 14: Go takes over

**Files:**
- Delete: `backend/`, the tests in `tests/` except `test_client.py` and what it needs, `e2e/serve.py`, `scripts/{dump-schema,test-parity,contract-check,measure-memory}.sh`, `scripts/contract_session.py`, `parity-exceptions.txt`
- Move: `backend-go/` → `backend/`
- Modify: CI, dependabot, `docker-compose.yml`, `pyproject.toml`, `pytest.ini`, `scripts/{go-dev,dev-backend,nas-update}.sh`, `scripts/test-nas-update.sh` (Python from its pinned image), `e2e/`, READMEs, the spec (an "Outcome" note)

- [ ] **Step 1:** First check that no repository's main still uses the hub's Python: the `grep` of Task 13, in all seven → nothing.
- [ ] **Step 2:** `tests/test_client.py` compares the Python fake with a hub in a container (`HUB_IMAGE`, default built from `backend/`); its people and tiles are made through the API. Run → all its tests pass.
- [ ] **Step 3:** Follow family-inventory commit `8131999` for the rest. `nas-update.sh` keeps its Python branch, for installations that come from Python. CI still publishes both image names.
- [ ] **Step 4:** `grep -rniE "python|uvicorn|alembic|pytest" --exclude-dir=node_modules --exclude-dir=docs .` → only what is still true: the client and its tests, the fakes in `deploy/`, the update script's branch, the table `alembic_version`.
- [ ] **Step 5:** All checks pass. PR `refactor!: the Go backend replaces the Python one`.
- [ ] **Step 6:** After the NAS uses the plain name: a small PR drops `backend-go` from CI; Andreas deletes that package.
