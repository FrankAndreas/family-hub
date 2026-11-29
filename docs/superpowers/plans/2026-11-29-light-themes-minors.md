# Light themes: the deferred small items – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. One PR per repo; each fix test-first.

**Goal:** The minor findings deferred in the light-themes PRs (hub #63, planner #31, chore #101, budget #198,
job-tracking #67, fitness #52, meal-planer) are fixed, so the three themes are equally finished in every app.

**Spec:** `docs/superpowers/specs/2026-11-29-light-themes-design.md`.

## Global Constraints

- WCAG AA in every theme; control outlines 3:1. Text on solid fills `text-page`.
- Package changes ship as `family-hub-theme` 1.1.1 (patch: no role added or renamed); every app bumps to it.
- Conventional PR titles; the user merges; tag `theme-v1.1.1` only with the user's OK.

## Task 1: family-hub-theme 1.1.1 and the hub

- **Disabled primary button readable** (was 1.25:1 in Pastel): `.btn-primary:disabled` gets `background: var(--fh-pressed)`
  and `color: var(--fh-muted)` instead of half opacity. Test: e2e — the disabled "Change PIN" button's text reaches
  4.5:1 against its background in all three themes.
- **Browser bar right from the first paint:** `theme-init.js` sets `<meta name="theme-color">` from a small map of the
  themes' `--fh-theme-color` (when the tag is parsed: at once, or on `DOMContentLoaded`). Tests: vitest — the map
  equals the CSS values; e2e — with a remembered `pastel` and `/api/me` held back, the tag is `#fbf7f1`.
- **Secondary buttons' outline 3:1:** hub `BUTTON_SECONDARY` `border-line-strong`, `BUTTON_DANGER` `border-danger`.
  Test: e2e — their border colour against the card reaches 3:1 in Light and Pastel.
- **Two fast theme changes don't flick back:** the Settings select keeps the picked value locally; a slower answer to
  an earlier pick doesn't apply its theme. Test: e2e — pick Pastel then Light at once; the page ends Light and stays.
- **The font is never inlined:** vitest — the woff2 is larger than Vite's inline limit and no app config here raises
  it (the CSP `default-src 'self'` blocks `data:` fonts).
- Release 1.1.1 after merge (user's OK).

## Task 2: every app — the theme-forced refresh at most once per theme

The login's theme differing from the stored person forces a people refresh. When the kept login is older than the
people (or during an outage, its grace answer) that repeated on every request. Rule: force at most once per person and
login theme (remember the theme a refresh was last forced for). Test per app (pytest): after one forced refresh that
leaves the row different, the next request makes no hub people call. Apps: planner, chore, budget, meal-planer,
job-tracking (fitness has no stored copy).

## Task 3: per app

- **planner:** other-month days in the month view get a quiet background (`bg-hover`) besides the muted number (test:
  e2e computed backgrounds differ); stale TopBar comment.
- **chore:** chart series from the theme's roles at render time (readable on white; test: e2e legend/tooltip ink and
  series colours equal theme roles); legend and tooltip items in ink; the family dashboard doesn't reset to Aurora
  before its family theme arrives (test: e2e with the theme answer held back, `data-theme` never `aurora` when the
  remembered theme is `pastel`); a failed family-theme save says so (test: e2e PUT answered 500 → alert).
- **budget:** the error banners' dismiss ✕ in ink; FamilyManager messages get `role="alert"`/`"status"` (test: e2e).
- **fitness:** axe also after "Personal records" shows, on an error message and on the undo row, in Light and Pastel;
  vitest — no access resets the theme, a hub outage doesn't.
- **meal-planer / job-tracking:** bump to 1.1.1 with Task 2.

Each: bump to 1.1.1, the app's tests, screenshots where the look changed, fresh review only for package/hub (Task 1).
