# Light themes, step 4: budget, meal-planer, job-tracking, fitness – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The four remaining hub-login apps show Aurora, Light and Pastel (each person's own look from the hub),
readable in all three, with the migration's deferred theme issues fixed — one pull request per app.

**Architecture:** As in family-planner (#31) and family-chore (#101): bump `family-hub-theme` to 1.1.0; fields get
`focus:ring-2 focus:ring-accent`; axe runs on every page per theme by changing only the person's `theme` in the
who-am-I answer the page sees (`page.route`); what axe finds in the light themes moves onto roles (typical: coloured
text on a tint of its own colour → `text-ink`; `opacity-*` faded text → `text-muted`; translucent fills under
`text-page` → solid); the backend's people refresh is forced when the login's theme differs from the stored row,
without turning a hub outage into a 503; the frontend resets the theme only on 401 or no access; nginx serves
`theme-init.js` with `Cache-Control: no-cache`.

**Tech Stack:** per app as today (React 19 + Vite + Tailwind v4; FastAPI; pytest; vitest; Playwright + axe).

**Spec:** `docs/superpowers/specs/2026-11-29-light-themes-design.md`.

## Global Constraints

- Package URL `https://github.com/FrankAndreas/family-hub/releases/download/theme-v1.1.0/family-hub-theme-1.1.0.tgz`.
- WCAG AA in every theme; text on solid fills `text-page`. Public repos: invented names only.
- One branch `feat/light-themes` and one PR per app, Conventional title
  `feat: light and pastel themes in <app>`; the user merges.
- A backend that validates theme ids gets `THEMES = ("aurora", "light", "pastel")` plus the planner's
  `test_themes_match_the_package` (run where the frontend packages are installed, step with `set -o pipefail`).
- The hub client's own 60 s session cache stays (ruled in the planner).

## Review Focus

1. Pages that are empty for a new test person (no bookings, recipes, jobs, workouts) hide coloured or faded text that
   only appears with data — each app's axe-per-theme test seeds at least one item of its main kind.
2. Charts and fixed data colours (budget categories, fitness series) on white: legend and lines distinguishable.
3. A hub outage: the theme stays (e2e with the who-am-I endpoint answering 503).
4. A theme changed in the hub shows without the people refresh's 60 s (pytest, as in the planner).
5. `theme-init.js` never cached long (static test of the nginx config, where the app has one).

---

### Per app (Tasks 1–4: family-budget-dashboard, meal-planer, family-job-tracking, fitness-tracker)

**Files (per app):** `frontend/package.json` (+ lock); the app's field classes (`frontend/src/ui.ts` or equivalent);
`frontend/src/AuthContext.tsx` / `App.tsx` (theme reset only on 401/no access); the backend's login dependency
(`auth.py`: the force-refresh condition); nginx config if present; tests in the app's own layout:
`tests/…` (pytest), `frontend/src/…test.ts` (vitest), `e2e/tests/theme.spec.ts`, the app's axe spec.

- [ ] **Step 1: Failing tests**
  - pytest `test_theme_change_in_the_hub_is_seen_at_once` and `test_a_look_that_differs_during_an_outage_keeps_the_person_in`
    (the outage one is a guard: prove it fails without the `try`).
  - e2e `a focused field shows a ring in the light themes`; `a hub outage keeps the theme`.
  - axe spec: every page walk runs per theme, with at least one seeded item on the main pages.
  - vitest: nginx serves `theme-init.js` with `no-cache` (only where the app has an nginx config).
- [ ] **Step 2:** Run → FAIL (for the right reasons; read each failure).
- [ ] **Step 3:** Bump; ring; reset rule; refresh condition with outage guard; nginx; fix what axe finds, roles only.
- [ ] **Step 4:** All suites → PASS; screenshots of the main pages in Light and Pastel (tablet).
- [ ] **Step 5:** Commit(s), fresh Opus review of the branch, fix Important findings test-first, push, open the PR.
