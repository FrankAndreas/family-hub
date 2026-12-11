# Brick Tidy in the family suite (2026-12-11)

## Intent

Brick Tidy (peer repo `brick-tidy`, the LEGO clean-up assistant) joins the family apps on the start page and looks
like them, but stays a standalone app that anyone can run without the hub. Andreas: "log in is not a hard requirement
(maybe the caddy container concept) — this would be the benefit it's usable for others outside the family-hub context,
but the look and feel should be the same."

## Goals

- The family look: brick-tidy uses `family-hub-theme` (Aurora, Hell, Pastell) with the same colours, shapes and font
  as the other apps.
- Behind the hub, each person sees their own hub theme. There is no second login and no picker.
- Without the hub, brick-tidy works exactly as it does today, plus a theme picker.
- An optional hub gate (`deploy/brick-tidy`, like `deploy/chat`) so that brick-tidy can be reached from outside
  through Cloudflare without exposing its paid AI keys to anyone.

## Non-goals

- No `family-hub-client` in brick-tidy, and no people, persons or per-person projects. The projects stay shared,
  which suits a family tidying the same boxes. Accounts remain a non-goal in brick-tidy's README.
- No Tailwind or Node build in brick-tidy. It stays plain HTML/JS/CSS served by FastAPI.
- No person colours and no hub language in brick-tidy.

## Anti-goals

- brick-tidy must not need the hub to start or work, and must not show hub-specific UI when it runs standalone.
- The gate must not let a client choose who it is or which theme it gets: hub headers that come in from outside are
  stripped.

## Approaches considered

1. **Plain tile only:** no look and no gate. Rejected because the look should be the same.
2. **Gate plus theme via CSS variables (chosen):** the theme's `--fh-*` variables work in plain CSS, with no Tailwind.
   The hub passes the person's theme through the gate in a header. brick-tidy stays standalone.
3. **Full hub-client integration** (as budget, planner, chore): a login in brick-tidy, its own people, Tailwind and a
   Node build. Rejected because it ties brick-tidy to the hub and costs far more for what is only a look.

## Design

### family-hub

- `GET /api/apps/{key}/forward-auth` also answers `X-Hub-Theme: <person.theme_or_default()>` on 200. The chat's
  Caddyfile doesn't copy it, so the chat is unchanged. Tests cover the header, including the default theme.
- New `deploy/brick-tidy/` modelled on `deploy/chat/`: `compose.yaml`, `Caddyfile`, `.env.example` and a smoke test.
  - `gate`: Caddy with the same pinned image as the chat. It is the only published port (`GATE_PORT`, suggested
    **8088**). First it strips incoming `X-Hub-User`, `X-Hub-Name` and `X-Hub-Theme`. Then it runs
    `forward_auth {$HUB_INTERNAL_URL}` with `uri /api/apps/bricks/forward-auth` and `copy_headers X-Hub-Theme`.
    Last it does `reverse_proxy brick-tidy:8080`.
  - Static files (`/style.css`, `/app.js`, `/theme/*`, the icons, `/manifest.webmanifest`, `/sw.js`) skip the hub
    check, as the chat's built files do. Photos and crops under `/media/` and all of `/api/` go through the hub.
  - `brick-tidy`: the GHCR image, with no published port, only on the gate's network plus outbound internet (for
    Brickognize, Rebrickable and the AI). The service name and `container_name` stay **`brick-tidy`**, and the folder
    keeps `./data` and `.env`. This lets brick-tidy's `scripts/nas-update.sh` (which looks for service `brick-tidy`
    in the folder's compose file) keep updating it nightly. The gated compose replaces the standalone one in the
    existing NAS folder, so the data is kept.
  - Signing out: brick-tidy has no sign-out, so there is no `/hub-logout` route.
- README_DOCKER.md gets a "Brick Tidy" section: port 8088, the tile (`app_key=bricks`, icon 🧱, who may use it), the
  DSM reverse proxy entry `lego.local.<domain>`, Cloudflare for outside, and how to move the existing NAS folder over.

### brick-tidy

- **Theme files, vendored:** `frontend/theme/` holds `theme.css`, `theme-init.js`, `fonts/nunito-latin.woff2` and
  `fonts/OFL.txt` from release `theme-v1.1.1`, plus a `VERSION` file. `scripts/update-theme.sh <version>` downloads
  the release `.tgz` and replaces them. *(My call: vendoring keeps dev, tests and the Docker build offline and
  simple; a build-time download would need a checksum and network access in CI.)*
- **theme.css works without Tailwind:** browsers drop the unknown `@theme inline` rule, and `@layer base` and
  `@layer components` are native cascade layers that use no `@apply`. So `<link rel="stylesheet" href="theme/theme.css">`
  gives the variables, the Nunito font, `body`, `.glass-card` and `.btn-primary`. brick-tidy's own unlayered
  `style.css` wins over the layers.
- **`style.css` rewritten onto the roles:** its own palette (`--bg`, `--accent` LEGO red, the `prefers-color-scheme`
  dark block) is replaced by `var(--fh-page)`, `--fh-surface`, `--fh-ink`, `--fh-muted`, `--fh-line`, `--fh-accent`,
  `--fh-success`, `--fh-warning`, `--fh-danger`, `--fh-radius-card` and the rest. Cards and buttons use
  `.glass-card` and `.btn-primary` where they fit. Text on solid state fills follows the theme rules (`--fh-page`, not
  a fixed white). The highlight boxes in "Find bricks" use theme roles too, and must stay visible on photos in all
  three themes. *(The builder checks this by eye.)*
- **First paint:** `index.html` loads `theme/theme-init.js` first in `<head>` (no flash), and
  `<meta name="theme-color">` follows the theme.
- **Which theme:** a new `GET /api/viewer` returns `{"theme": <X-Hub-Theme if it is one of the known themes, else
  null>}`. It is only cosmetic: a header someone sends to a standalone instance changes nothing but colours, and
  behind the gate Caddy strips it first. On load, `app.js` asks `/api/viewer`:
  - If it gets a theme (behind the hub), it applies it and remembers it, and shows **no picker**.
  - If it gets `null` (standalone), it keeps the remembered or default theme and shows a small theme picker (Aurora,
    Hell, Pastell) in the top bar or a settings spot. The choice is kept in `localStorage` under `family-theme`, the
    same key as the package.
  - `applyTheme` logic: the package's `index.js` is an ES module and `app.js` is a classic script. The builder either
    loads it with `import()` or keeps a small copy in `app.js` that matches `index.js` (theme list, default,
    storage key, browser bar colour).
- **Service worker:** the shell cache name is bumped, and the theme files are added to the shell list.
- **The app icon** stays the LEGO brick. Its red is a logo, not a role.
- **README:** a "Family look and the hub" section (theme picker, optional gate in family-hub `deploy/brick-tidy`),
  and a warning that running it reachable from outside without a gate exposes the AI keys to anyone.

## Order and PRs

1. family-hub: the `X-Hub-Theme` header (small, can merge first).
2. brick-tidy: the theme, `/api/viewer` and the picker. It works standalone right away.
3. family-hub: `deploy/brick-tidy` and its docs, with a smoke test like the chat's.

## Left to the builder

- Where exactly the picker sits, and the details of each restyled component.
- How much of `.glass-card` / `.btn-primary` to use versus own rules on the role variables.
- Whether `/api/viewer` lives in an existing router or a new one.
- Setting up the NAS (the tile, the reverse proxy, Cloudflare) is for Andreas to do, following README_DOCKER.md.
