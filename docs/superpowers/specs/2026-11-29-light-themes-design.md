# Two light themes for the family apps ("Light" and "Pastel")

Status: worked out with the user in chat on 2026-11-29 (builder check done); approved by the user 2026-11-29. Points marked "my call" are the
author's. Builds on `2026-11-28-themes-design.md` (roles, package, theme per person), which is done in all apps.

## Intent

The user wants the family apps to be able to look light, friendly and soft, like the Daely family wall calendar
(product video analysed 2026-11-29), as an alternative to the dark "Aurora" look. Each person picks their look in the
hub. The user looked at two directions as mock-ups of a chore page and liked both, so **both become themes**:

- **Light** ("Hell", mock-up A): white cards with thin lines on a cool light grey, a rounded font, one calm blue for
  buttons and links, orange for "today". Closest to the calendar grid in the video.
- **Pastel** ("Pastell", mock-up B): warm cream page, borderless white cards with a soft shadow, rounder corners, a
  pastel gradient button with dark text, coral accent. Closer to Daely's colourfulness.

What the video shows and both themes take over: near-white calm surfaces, very fine lines, a rounded sans-serif
(Nunito-like), dark grey instead of black text, pastel tints, an orange "today" marker, generous spacing and large
radii, almost no shadow.

## Goals

- Two new themes in `family-hub-theme`: `light` and `pastel` (ids; shown as "Hell"/"Light" and "Pastell"/"Pastel").
- The hub's theme picker (already built, hidden while there is one theme) shows all three; every app that logs in
  through the hub follows the person's choice.
- The two pages without login follow a **family theme a parent sets** (the user's choice): the planner's wall (already
  has `wall_theme` in the planner's settings) and family-chore's family dashboard (new).
- The deferred theme issues from the migration are fixed (list below), since a second theme makes them visible.
- Every theme is readable: WCAG AA for text (4.5:1, large text 3:1) and 3:1 for control outlines and focus, checked
  automatically.

## Non-goals

- **Person colours** (each person's own colour on their events, tasks, avatar ring): agreed with the user to come
  later as its own feature, for all themes. Pastel's tinted cards in the mock-up were coloured by position; until
  person colours exist, Pastel's cards are white.
- Changing layouts, spacing or components; the themes change values only (colours, radii, shadow, blur, font). The
  one exception is the planner's "today" circle (below).
- Following the operating system's dark/light setting; a theme per device.
- The Daely name, logo or exact colours: the themes are "in the spirit of", named Light and Pastel (my call: Daely is
  someone else's brand).
- Brightville, kids-games, brick-tidy.

## Anti-goals

- A light theme in which some corner of some app still looks dark-only (white text on white, dark hover overlays,
  `bg-black/…` shadows, hard-coded hex) — the e2e check per theme is there to catch this.
- Text or buttons that are hard to read, especially muted text and the pastel button.

## Approaches

- **A. Two more value blocks in the shared package (chosen).** The migration made every app read roles only; a theme
  is a `[data-theme='…']` block. Adding themes is mostly values plus making the theme lists and checks cover them.
- B. A copy of the light values per app: rejected in the first design (drift across seven repos).
- C. Only one light theme now, the other later: the user wanted both; the marginal cost of the second is one more
  value block, one picker entry and one more pass of the per-theme e2e check.

## How it works

### Package (`family-hub/theme`)

- `theme.css`: blocks `[data-theme='light']` and `[data-theme='pastel']`, each defining every `--fh-*` role the
  Aurora block defines, plus `color-scheme: light`. Starting values from the mock-ups (tuned to pass the contrast
  check; the builder may shift shades):

  | Role | Light | Pastel |
  |------|-------|--------|
  | page | `#f4f5f7` | `#fbf7f1` |
  | page-glow | `none` | `none` |
  | surface | `#ffffff` | `#ffffff` |
  | surface-strong | `#ffffff` | `#ffffff` |
  | field | `#ffffff` | `#ffffff` |
  | line / line-strong | `#e5e7eb` / `#8b919c` | `#efe7dc` / `#958c80` |
  | ink / muted | `#2d3340` / `#5f6673` | `#33302c` / `#6a645c` |
  | accent / accent-2 / accent-3 | `#2f6fae` / `#b8571c` / `#7a68c9` | `#b44a26` / `#2f8a78` / `#7a68c9` |
  | success / danger / warning | `#1f7a52` / `#c0392b` / `#8a5a00` | `#24685a` / `#b8372b` / `#8a5a00` |
  | on-accent | `#ffffff` | `#33302c` |
  | hover / pressed | `rgba(16,24,40,.04)` / `.08` | `rgba(120,90,50,.06)` / `.10` |
  | button-from → to | `#2f6fae` → `#2f6fae` | `#f6a5c0` → `#f9c58d` |
  | radius card / control | `14px` / `10px` | `20px` / `14px` |
  | shadow-card | `0 1px 2px rgba(16,24,40,.05)` | `0 2px 10px rgba(120,90,50,.06)` |
  | blur-glass | `0px` | `0px` |
  | font-sans | `'Nunito', system-ui, …` | same |

  Pastel cards have no visible border: its `line` is close to the page colour; `.glass-card`'s border stays.
- **Text on fills** (my call, after the builder check; it matches today's code): `on-accent` is the text on the
  primary button only (`button-from`/`button-to`); in Pastel it is dark. Solid `accent` and state fills carry
  `text-page`, as the apps already do. The check therefore tests `on-accent` on both button ends and `page` on
  `accent`, `success`, `danger`, `warning`; no new role. Pastel's coral is darkened until cream text passes 4.5:1 on it
  and it passes 4.5:1 as link text on the page (both hold around `#b44a26`); likewise any `accent-2`/`accent-3` used
  as text is tuned to 4.5:1.
- **State colours are dark in the light themes** (Aurora's are light). Apps already put `text-page` on solid state
  fills (white on dark green in Light: fine) and `text-<state>` on `<state>/15`-style tints: both must pass the check.
- **Font:** Nunito (variable, latin subset, SIL OFL) ships inside the package as `fonts/nunito-latin.woff2` with its
  licence, declared by `@font-face` in `theme.css`, so it loads from the app's own origin (no font CDN; the apps'
  CSP stays as it is). Aurora keeps Inter/system (my call).
- **Opaque surface:** the to-do "no opaque surface role" is answered by `surface-strong` being opaque in the light
  themes; apps that use `bg-page/<opacity>` for solid dialogs keep working (light page). The builder checks each
  app's dialogs in each theme.
- **`theme-color`:** a new role `--fh-theme-color` (Aurora `#0f172a`, Light `#f4f5f7`, Pastel `#fbf7f1`);
  `applyTheme` sets `<meta name="theme-color">` from it, so the phone's browser bar follows the theme.
- `index.js` / `theme-init.js`: `THEMES = ['aurora', 'light', 'pastel']` in both (kept in step by a package test).
- **Checks in the package:** a test that every theme block defines every role of the `@theme inline` list; a contrast
  script over the theme values (the pairs above: ink/muted on page, surface and field; on-accent on button ends and
  accent; each state on page and on its tint; line-strong and accent on surface at 3:1) run in the hub's CI.
- Release `theme-v1.1.0` (minor: new themes, no role renamed).

### Hub

- `config.THEMES = ("aurora", "light", "pastel")`; `PATCH /api/me` accepts them (422 otherwise, as today).
- The Settings picker appears (it shows when `THEMES.length > 1`); names via i18n (de: Aurora, Hell, Pastell; en:
  Aurora, Light, Pastel). Choosing applies at once (`applyTheme`) and saves.
- `family-hub-client`: no change needed beyond passing the theme through (already a `str`).

### Pages without login: the family theme

- Planner wall: `wall_theme` already exists in the planner's settings, picked by a parent; it gains the new themes via
  `config.THEMES`. Fix: the wall applies a changed wall theme without a reload (it already polls `/api/config`).
- family-chore `/family-dashboard`: the same pattern as the planner (my call, rather than one family setting in the
  hub: the planner's is built and tested, and the hub has no family-wide settings today). A `family_dashboard_theme`
  setting a parent picks in chore's admin settings, returned by the dashboard's public endpoint, applied by the page
  (also when it changes while open).

### Each app (budget, meal-planer, planner, job-tracking, fitness, chore)

One pull request per app:
- bump `family-hub-theme` to `theme-v1.1.0` and the backend's known theme list where an app has one;
- the deferred fixes below that apply to it;
- a Playwright test that logs in, then for each theme sets it (fake hub), opens the app's main pages and runs axe
  (colour contrast included) — replacing today's single "has `data-theme="aurora"`" test;
- before/after screenshots of the main pages in Light and Pastel in the PR;
- whatever an app still has that only works on a dark page (found by the screenshots and axe) is moved onto roles.

### Deferred fixes from the migration (all apps)

- `/api/me` theme can be up to 60 s behind the hub (people refresh throttle): refresh when the session's theme differs
  from the hub's, as for role.
- `applyTheme(null)` on `hub_unavailable` resets a logged-in person's theme during a hub outage: reset only on
  401/no access.
- Planner: "today"/"now" use the `danger` role. **"Today" becomes a filled circle with the day number in it, as in
  the video** (the user's choice, 2026-11-29; in all three themes): the circle is `bg-accent-2`, the number
  `text-page` and bold, so `accent-2` is tuned per theme until the number passes 4.5:1 on it (a strong orange in
  Light, around `#b8571c`; Pastel's and Aurora's `accent-2` likewise). The "now" line uses `accent-2` too. This is the
  one component change of this work (month and week grids). Backend and package theme lists can drift — a test
  compares them.
- family-chore: check its nginx never caches the unhashed `/theme-init.js` long.

### Order (my call)

1. Hub: package (themes, font, checks, `theme-color`), release `theme-v1.1.0`, picker, its own two-theme e2e.
2. family-planner (wall theme, "today" role). 3. family-chore (family dashboard theme). 4. budget, 5. meal-planer,
6. job-tracking, 7. fitness-tracker. Each app stays deployable on its own: an app on `v1.0.0` keeps working with a
person whose theme is `light` (unknown theme → Aurora).

## Constraints

- Same stack as before (React 19, Vite 8, Tailwind v4, TypeScript; Docker on the NAS; images build without git).
- Public repositories: no names, addresses or domains in themes, tests or screenshots.
- German and English for new text.
- PR titles in Conventional Commits; the user merges.

## Left to the builder

- Final shades within each theme's character, as long as the contrast check passes.
- How the contrast script is written (Node script in the package, like `check-colors.mjs`).
- Per app: which pages the per-theme e2e visits (at least every page the app's existing axe tests visit).
