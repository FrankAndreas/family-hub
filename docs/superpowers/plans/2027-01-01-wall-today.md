# Wall: today's chores and the menu: plan

**Goal:** the wall's new "today" screen with open chores and the menu.
**Spec:** `docs/superpowers/specs/2027-01-01-wall-today-design.md` (contract, limits and names are there).
**Stack:** Go (Huma, sqlc), React, Playwright. Tests first; each repo's whole suite before its PR.

## Review focus

- An app answers garbage, or an old version's 404: its part is left out, the other stays (task 2).
- Past midnight, before the apps made the new day: yesterday's chores aren't shown as today's (tasks 2, 3).
- Many people and chores: nobody disappears (task 3).
- No key set in an app, an empty `X-Wall-Key`: refused, never "equal to empty" (tasks 4, 5).
- A chore's or recipe's very long name: cut on one line (task 3).

## Tasks

- [x] 1. Hub, settings: table `wall_today` in `backend/internal/db/added.sql`; `wall.Settings.TodaySeconds`;
  `today_seconds` in the settings and the config. Tests: default 20 also beside a stored `wall_settings` row, bounds, an older
  database gets the table and keeps its version.
- [x] 2. Hub, fetching: `backend/internal/wall/today.go` with
  `NewToday(choresURL, mealsURL, key string) *Today` and `(*Today).Now(ctx) (any, bool)`; `CHORES_URL`, `MEALS_URL`,
  `WALL_KEY` in config; `GET /api/wall/today`; `screens.today`. Tests: shape, one part missing, both missing, cache,
  outage, another day, key sent and not forwarded on a redirect.
- [x] 3. Hub, page: `frontend/src/wall/TodayScreen.tsx`; `fitChores(people, maxRows)` and the cycle in `rotation.ts`; field
  in `WallSettings.tsx`; texts de/en; browser tests with the fake apps; README, README_DOCKER, compose, `.env.example`.
  PR in family-hub.
- [ ] 4. Chores: `GET /wall` in `backend/internal/wall`, `WALL_KEY`. Docs, PR in family-chore.
- [ ] 5. Meals: `GET /api/wall` in `backend/internal/api/wall.go`, `WALL_KEY`. Docs, PR in family-meal-planner.
