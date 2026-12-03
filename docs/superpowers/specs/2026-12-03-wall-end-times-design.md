# Wall calendar: end times (short design)

## Why

The wall's calendar shows only when an event starts; whoever passes by also wants to see how long it lasts or whether
it is still on.

## Approaches

- A. Start and end in one line, same size ("16:00–17:30"): the time column grows ~50 px, titles get cut a quarter
  earlier on the iPad (a day's column is ~480 px).
- **B. End below the start, smaller and dimmer (picked):** titles keep their width, the start stays the big thing
  readable from 2–3 m; rows get taller, so a day shows 6 entries before "+ n weitere" instead of 7.
- C. End after the title, small: compact, but it moves with the title's length and is lost when the title is cut.

## Design

- The start's line stays as is; below it, in a smaller muted line, "–17:30".
- *(Builder's call)* No end line when end = start (no duration), on all-day entries ("ganztags") or on an event's last
  day when it began earlier ("bis 17:30", as before).
- *(Builder's call)* An event that starts today and ends on a later day shows "→" below its start.
- `MAX_ROWS` 7 → 6; the "+ n weitere" browser test follows.

## Tests

- vitest: `eventTime` gives the end on the same day, "continues" for a later day, nothing for end = start.
- Playwright: the wall shows "–<end>" below a start; the full day ends with "+ 4 more" (9 events, 6 rows → 5 + 1 line).
