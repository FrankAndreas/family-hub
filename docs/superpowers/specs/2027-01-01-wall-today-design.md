# Wall: today's chores and the menu (short design, family-hub#71)

Approved by Andreas on 2027-01-01.

## Why

The wall shows today's and tomorrow's events since December 2026. What is still to do at home today and what there is to
eat are in two other apps; whoever walks past should see them, too, without touching anything.

## What it is

A new screen in the rotation, right after the calendar:

```
┌──────────────────────────────────────────────────┐
│ Ämtli heute               Menü             17:20 │
│ ● Lena  Tisch decken      Heute                  │
│ ● Lena  Zimmer            Zmittag  Resten        │
│ ● Max   Abfall            Znacht   Älplermagronen│
│ ● Mama  alles erledigt ✓  Morgen                 │
│                           Znacht   Gemüsesuppe   │
└──────────────────────────────────────────────────┘
```

- **Chores**: each person's open chores of today, in their colour. Done ones (also those waiting for a parent's look) go
  away; who has done all theirs gets "alles erledigt ✓". No points, rewards or photos.
- **Menu**: the meals of today and tomorrow, by name only.
- Asked every 5 minutes.
- A part that is missing (not set up, unreachable, nothing in it) leaves the whole screen to the other; without both,
  the screen leaves the rotation.
- A setting for how long it stays, beside the other screens' (5–600 s, default 20).

## Goals, non-goals, anti-goals

- Goals: readable from 2–3 m on the old iPad; each app gives out only what the wall shows.
- Non-goals: ticking chores off on the wall; a picker for which apps appear and in what order (an app is left out by
  leaving its address empty); more apps than these two.
- Anti-goals: names, chores or meals readable without the key, or from outside.

## Approaches

1. **A screen of its own** (picked): large text, the calendar stays as it is; one more screen in the round.
2. Below the events on the calendar screen: everything at once, but about three events a day would be left and the text
   too small for 2–3 m.

For the way the hub gets in:

1. **A shared key, and an endpoint made for the wall** (picked): the hub has no person's login when nobody is logged in,
   and both apps have all their routes behind one.
2. Endpoints open to anyone at home, as the planner's: no key to set up, but the chores' names and the menu would be there
   for every device and, under another name (DNS rebinding), for web pages.

## How

- `WALL_KEY` (the same in the three `.env`), sent by the hub as `X-Wall-Key`. The hub also gets `CHORES_URL` and
  `MEALS_URL`. The hub follows no redirect with the key.
- Both apps: `GET <app>/api/wall`. Without `WALL_KEY` set there: 404. Through the Cloudflare tunnel, or with another key:
  403 `wall_key`. The comparison takes the same time whatever is wrong.
  - chores: `{"date": "2027-01-01", "people": [{"name": "Lena", "color": "#ff0000", "open": ["Tisch decken"]}]}`: who has
    chores today, by name; `color` may be null; `open` is empty when all is done.
  - meals: `{"days": [{"date": "2027-01-01", "meals": [{"slot": "dinner", "title": "Älplermagronen"}]}]}`: today and
    tomorrow, in the day's order. A meal is a recipe's title or the note.
- *(Builder's call)* Two shapes, not the one shape of the issue: "all done" and the meals' slots don't fit a list of
  titles with a time. A third app means a few lines in the hub.
- Hub: `GET /api/wall/today` (wall guard: at home, under its names), `{"date", "chores": [...]|null, "menu": [...]|null}`;
  404 `no_today` without both. An app's answer is used for a minute; when the app fails, the last good one for 30 minutes
  (an update takes less), and never on another day than it is for.
- *(Builder's call)* The seconds are in a new table (`wall_today`, `added.sql` as in the meal planner): the version stays
  0010, so the hub of before still takes the database after an undone update.
- *(Builder's call)* Full lists: every person keeps at least a line; what doesn't fit is "+ n" at the person's last line.
  A day of the menu has at most four lines.

## Left to the builder

Font sizes and widths; the log's wording.
