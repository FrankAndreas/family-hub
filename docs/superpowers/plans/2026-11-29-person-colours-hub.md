# Person colours, step 1: the hub – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A person picks their own colour in the hub's Settings, next to the theme.

**Architecture:** `PATCH /api/me {color}` exists and reissues the login when something changed (PR #64). Only the
Settings page is new: a colour input that saves once after dragging stops, in the same serialized way as the theme.

**Tech Stack:** React 19 + Vite + Tailwind v4, FastAPI, pytest, vitest, Playwright + axe.

**Spec:** `docs/superpowers/specs/2026-11-29-person-colours-design.md`.

## Global Constraints

- A person without a colour shows `DEFAULT_PERSON_COLOR` (`#64748b`, `frontend/src/person.ts`).
- No automatic adjustment per theme, no contrast warning, free colour picker.
- WCAG AA, axe clean in all three themes. Conventional PR title; the user merges.

## Review Focus

1. Dragging through the picker: one save after the drag stops, not one per step — Task 1 e2e counts PATCHes.
2. A failed save shows what the hub has, not the unsaved colour — Task 1 e2e with PATCH answered 500.
3. A person without a colour sees `#64748b` in the input, and nothing is saved until they pick — Task 1 e2e.
4. The colour from the people management (a parent) and from Settings is the same value — Task 1 pytest exists
   (`PATCH /api/me` color); no new backend code.
5. Keyboard: the input has a visible label "Meine Farbe" and is reachable by Tab — axe + `getByLabel`.

---

### Task 1: "Meine Farbe" in Settings

**Files:** create `frontend/src/components/ColorInput.tsx` (a copy of family-planner's
`frontend/src/settings/ColorInput.tsx`: shows at once, `onCommit` `COMMIT_MS = 500` after the last change or on
unmount; classes from the hub's `INPUT` + `h-10 w-16`); modify `frontend/src/pages/Settings.tsx` (beside the theme
select), `frontend/src/locales/de.ts` (`settings.color: 'Meine Farbe'`), `en.ts` (`'My colour'`); tests
`frontend/src/components/ColorInput.test.tsx` (new), `e2e/tests/theme.spec.ts`.

- [ ] **Step 1: Failing tests**
  - vitest `saves once after the last change` (fake timers: three changes within 500 ms → `onCommit` once with the
    last value) and `saves a pending change when it goes away` (unmount before 500 ms → `onCommit` called).
  - e2e `a person picks their colour in Settings`: log in, set `#ff8800` in "Meine Farbe" (fill the input) → within
    2 s exactly one `PATCH /api/me` with `{color: '#ff8800'}`; reload → the input shows `#ff8800`; reset to null via
    the API after.
  - e2e `a person without a colour sees the default`: `/api/me` color null → input value `#64748b`, no PATCH.
  - e2e `a failed colour save shows the hub's colour`: PATCH routed to 500 → the error is shown and the input returns
    to the colour `/api/me` answers.
- [ ] **Step 2:** `npm test` and `npx playwright test theme.spec.ts` (with `E2E_PYTHON=../venv/bin/python`) → FAIL
  (no component, no label).
- [ ] **Step 3:** Implement. `setColor(color)` in Settings: `other.run` → `api.patch('/api/me', {color})` →
  `reload()`; on failure `reload()` and rethrow (the theme's serialized-save pattern is not needed: the input commits
  once).
- [ ] **Step 4:** `npm run lint && npm test && npm run build`, full e2e, axe → PASS. Screenshot of Settings in the
  three themes for the PR.
- [ ] **Step 5:** Commit `feat: a person picks their own colour in Settings`.
