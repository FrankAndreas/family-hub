# Light themes, step 1: the theme package and the hub – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `family-hub-theme` 1.1.0 has the themes `light` and `pastel` next to `aurora` (values, Nunito font,
`theme-color`, checks that every theme defines every role and is readable), and the hub lets each person pick one.

**Architecture:** A theme stays one `[data-theme='…']` block of `--fh-*` values in `theme/theme.css`; `THEMES` in
`index.js` and `theme-init.js` lists them. Checks live in the hub frontend, which installs the package as
`file:../theme`: a vitest suite for the package's shape and `scripts/check-theme-contrast.mjs` (in `npm run lint`,
like `check-colors.mjs`) for contrast. The hub's backend accepts the new ids; its Settings picker (already built,
shown when `THEMES.length > 1`) appears.

**Tech Stack:** CSS custom properties, Tailwind v4 `@theme inline`, plain ES module package, React 19 + Vite,
FastAPI, vitest, Playwright + axe.

**Spec:** `docs/superpowers/specs/2026-11-29-light-themes-design.md` (builds on `2026-11-28-themes-design.md`).

## Global Constraints

- Theme ids `light`, `pastel`; names de "Hell", "Pastell", en "Light", "Pastel".
- WCAG AA: text 4.5:1 (large text 3:1), control outlines and focus 3:1 — checked automatically.
- `on-accent` is text on the primary button only (both gradient ends); solid `accent`/state fills carry `text-page`.
- "Today" (planner, step 2) is `bg-accent-2` with a bold `text-page` number: `page` on `accent-2` passes 4.5:1 in
  every theme.
- Font: Nunito variable, latin subset, SIL OFL, inside the package, loaded from the app's origin; Aurora keeps Inter.
- No role renamed or removed (minor release `theme-v1.1.0`); an app on 1.0.0 shows Aurora for a `light` person.
- Public repo: no names or domains in tests and screenshots. German and English for new text.
- Tagging `theme-v1.1.0` only after the user merged and said OK.

## Review Focus

1. Changing the theme in Settings applies at once and survives a reload without an Aurora flash (theme-init) — Task 5
   e2e.
2. A shared iPad: after logout the login screen is Aurora even though the last person chose Pastel — Task 5 e2e.
3. Focus rings, field outlines and disabled buttons stay visible on white (3:1) — Task 2 contrast pairs, Task 5 axe.
4. Dialogs, menus, hover overlays and error boxes in the hub readable in both light themes — Task 5 axe on every
   page/state of `a11y.spec.ts` per theme, plus screenshots.
5. The font really loads under the hub's CSP (`default-src 'self'`) in a production build — Task 3 e2e
   (`document.fonts.check`).

---

### Task 1: Light and Pastel values, theme lists, completeness test

**Files:**
- Modify: `theme/theme.css` (two blocks after Aurora; `--fh-theme-color` in all three)
- Modify: `theme/index.js`, `theme/index.d.ts` (unchanged types), `theme/theme-init.js`
- Test: `frontend/src/themePackage.test.ts` (new), `frontend/src/theme.test.ts`

**Interfaces:**
- Produces: `THEMES = ['aurora', 'light', 'pastel']`; CSS blocks `[data-theme='light']`, `[data-theme='pastel']`;
  role `--fh-theme-color` (Aurora `#0f172a`, Light `#f4f5f7`, Pastel `#fbf7f1`).

- [ ] **Step 1: Failing tests** in `themePackage.test.ts` (read `../../theme/theme.css`, `index.js`, `theme-init.js`
  with `fs`):
  - `every theme defines every role`: the `--fh-*` names used in `@theme inline` plus `--fh-page-glow` and
    `--fh-theme-color` are each defined in the `aurora`, `light` and `pastel` blocks.
  - `light themes say so to the browser`: `light` and `pastel` blocks contain `color-scheme: light`.
  - `theme-init knows the same themes`: the array literal in `theme-init.js` equals `THEMES`.
  - In `theme.test.ts`: `expect(THEMES).toEqual(['aurora', 'light', 'pastel'])`; `applyTheme('pastel')` returns and
    sets `pastel`.
- [ ] **Step 2:** `cd frontend && npx vitest run src/themePackage.test.ts src/theme.test.ts` → FAIL (no blocks, one theme).
- [ ] **Step 3:** Add the blocks with the spec's table values (Light accent-2 `#b8571c`, Pastel accent `#b44a26`),
  `--fh-blur-glass: 0px`, `--fh-page-glow: none`, `--fh-font-sans` still Inter for now (Task 3 switches it); extend both
  lists.
- [ ] **Step 4:** Same command → PASS; `npm run lint && npm test && npm run build` green.
- [ ] **Step 5:** Commit `feat(theme): light and pastel values, three themes in the lists`.

### Task 2: Contrast check over every theme

**Files:**
- Create: `frontend/scripts/check-theme-contrast.mjs`
- Modify: `frontend/package.json` (`check-contrast` script, appended to `lint`), `theme/theme.css` (shades that fail)

**Interfaces:**
- Produces: `export function themeValues(css: string): Record<theme, Record<role, string>>`,
  `export function contrast(fg: string, bg: string): number` (rgba composited over the theme's `page`, then over
  `surface` where the pair says so), `export function failures(css): string[]` — lines like
  `pastel: muted on surface 4.1 < 4.5`. Runs only when executed directly (realpath check as in family-chore); `--self-test`.

- [ ] **Step 1: Self-test first** (RED: script missing): `contrast('#000000', '#ffffff')` ≈ 21; `contrast('#777777',
  '#ffffff')` ≈ 4.48; a two-theme CSS fixture with `--fh-muted: #999999` on white yields exactly one failure naming
  `muted on surface`.
- [ ] **Step 2:** `node scripts/check-theme-contrast.mjs --self-test` → fails (file missing).
- [ ] **Step 3:** Implement. Pairs per theme (fg on bg ≥ min):
  `ink`, `muted` on `page`, `surface`, `field` ≥ 4.5 · `on-accent` on `button-from`, `button-to` ≥ 4.5 ·
  `page` on `accent`, `accent-2`, `success`, `danger`, `warning` ≥ 4.5 · `accent`, `success`, `danger`, `warning`
  on `page` and `surface` ≥ 4.5 · each of `success`, `danger`, `warning` on its own 15 % tint over `surface` ≥ 4.5 ·
  `line-strong`, `accent` on `surface` ≥ 3.
- [ ] **Step 4:** `node scripts/check-theme-contrast.mjs` → lists failures; tune only the failing values in
  `theme.css` (keep hue: Light's orange orange, Pastel's coral coral) until it passes. Aurora must pass unchanged; if
  an Aurora pair fails, ledger a ruling (it is the shipped look) and exempt that pair by name with the reason.
- [ ] **Step 5:** `npm run lint` green (includes the check); commit `feat(theme): contrast check for every theme`.

### Task 3: Nunito in the package

**Files:**
- Create: `theme/fonts/nunito-latin.woff2` (from `@fontsource-variable/nunito` 5.x, file `nunito-latin-wght-normal.woff2`), `theme/fonts/OFL.txt`
- Modify: `theme/theme.css` (`@font-face` `'Nunito'`, `font-weight: 200 1000`, `font-display: swap`,
  `src: url('./fonts/nunito-latin.woff2') format('woff2')`; light/pastel `--fh-font-sans: 'Nunito', system-ui, sans-serif`),
  `theme/package.json` (`files` + `fonts/`), `.github/workflows/pr-checks.yml` (expected file list),
  `theme/README.md` (font and licence)
- Test: `frontend/src/themePackage.test.ts`, `e2e/tests/theme.spec.ts`

- [ ] **Step 1: Failing tests:** vitest `the font ships with the package` (`package.json` `files` contains `fonts`,
  the woff2 and OFL exist, `theme.css` has an `@font-face` for `Nunito` pointing at `./fonts/nunito-latin.woff2`);
  e2e `the light themes load their font`: log in, set `pastel` via `PATCH /api/me` (page.request), reload, expect
  `await page.evaluate(() => document.fonts.load('16px Nunito').then(f => f.length))` > 0 and the body's computed
  `font-family` to start with `Nunito`.
- [ ] **Step 2:** Run both → FAIL.
- [ ] **Step 3:** Add files and CSS; Vite emits the font as a hashed asset (not inlined: > 4 KB).
- [ ] **Step 4:** vitest, `npm run build`, the e2e test → PASS (the e2e runs against the built app with nginx headers
  if the suite does; otherwise check `font-src` falls under `default-src 'self'` and note it).
- [ ] **Step 5:** Commit `feat(theme): Nunito for the light themes, shipped in the package`.

### Task 4: The browser bar follows the theme

**Files:**
- Modify: `theme/index.js` (`applyTheme` sets `<meta name="theme-color">` content to the computed
  `--fh-theme-color` after setting `data-theme`; no meta → nothing), `theme/theme-init.js` (same at start),
  `frontend/index.html` (keeps `#0f172a` as the initial value)
- Test: `frontend/src/theme.test.ts`, `e2e/tests/theme.spec.ts`

- [ ] **Step 1: Failing tests:** vitest with a stubbed `document.querySelector` meta and `getComputedStyle` returning
  `#fbf7f1`: after `applyTheme('pastel')` the meta's `content` is `#fbf7f1`; without a meta it does not throw.
  e2e: after setting `pastel` and reloading, `meta[name=theme-color]` has `content` `#fbf7f1`.
- [ ] **Step 2:** Run → FAIL. **Step 3:** Implement (trim the computed value). **Step 4:** PASS, lint, build.
- [ ] **Step 5:** Commit `feat(theme): theme-color follows the theme`.

### Task 5: The hub offers the three themes

**Files:**
- Modify: `backend/app/config.py` (`Theme = Literal["aurora", "light", "pastel"]`, `THEMES`), `client/family_hub_client/fake.py` only if it lists themes
- Modify: `frontend/src/locales/de.ts` (`themes: { aurora: 'Aurora', light: 'Hell', pastel: 'Pastell' }`), `en.ts`
  (`Light`, `Pastel`); `frontend/src/pages/Settings.tsx` (on change: `applyTheme(theme)` right away, then save)
- Modify: any hub component that only works on a dark page (found by Step 4's axe run and screenshots) → roles
- Test: `tests/test_people.py`, `e2e/tests/theme.spec.ts`, `e2e/tests/a11y.spec.ts`

- [ ] **Step 1: Failing tests:**
  - pytest `test_own_theme`: `light` and `pastel` → 200 and returned; `daely` → 422.
  - pytest: a test that `config.THEMES` equals the `THEMES` array parsed from `theme/index.js`.
  - e2e `a person picks a theme in Settings`: log in, select `Pastell`/`Pastel` in the theme select, expect
    `data-theme="pastel"` without reload; reload → still `pastel`, and `data-theme` is `pastel` already in the first
    paint (`page.waitForFunction` not needed: check it on `domcontentloaded`); log out → `aurora` on the login screen
    and `family-theme` remembered as `aurora`; set back to Aurora at the end (shared database).
  - `a11y.spec.ts`: run the logged-in walk once per theme (`for (const theme of ['aurora', 'light', 'pastel'])`,
    setting it by `PATCH /api/me` and resetting to `aurora` in `afterEach`).
- [ ] **Step 2:** `.venv/bin/pytest tests/test_people.py` and the e2e specs → FAIL.
- [ ] **Step 3:** Implement; fix what axe finds in the light themes with roles only (no per-theme CSS in the hub).
- [ ] **Step 4:** Full pytest, `npm run lint && npm test && npm run build`, full e2e → PASS. Screenshots of Start,
  Settings, Manage, login screen in all three themes (desktop and phone) for the PR.
- [ ] **Step 5:** Commit `feat: pick Aurora, Light or Pastel in the hub's settings`.

### Task 6: Release 1.1.0

**Files:** `theme/package.json` (`"version": "1.1.0"`), `theme/README.md` (themes, `theme-color`, font, upgrade note:
apps add nothing but the version bump; backends that validate theme ids add `light`, `pastel`).

- [ ] **Step 1:** pr-checks' package file list check passes locally (`cd theme && npm pack --dry-run --json`).
- [ ] **Step 2:** Commit `chore(theme): family-hub-theme 1.1.0`. After the PR is merged and the user says OK: tag
  `theme-v1.1.0` and watch `theme-release.yml`.
