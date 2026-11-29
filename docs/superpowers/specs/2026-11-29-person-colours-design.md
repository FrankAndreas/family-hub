# Person colours – Design

## Intent

Each person has one colour. In the planner you recognise your own appointments by it at a glance, and the same colour
marks your chores in family-chore ("Ämtli"), so a person finds themselves by one sign in both apps. The colour is the
same in every theme (Aurora, Hell, Pastell).

## Goals

- A person picks their own colour in the hub's Settings, next to the theme. Parents can still set it in the people
  management (exists).
- Planner: a calendar that belongs to a person always shows that person's colour. Only calendars without a person
  (family, holidays, imported shared ones) have their own colour (or the family colour).
- family-chore: the person's colour marks
  - each task card with a coloured left edge in the assignee's colour (the planner's events already have that edge, so
    both apps share the sign),
  - the person's name and avatar (a filled circle with the initial in their colour; a short colour bar next to the name
    in a group heading), on the family dashboard (tasks, claim dialog, redeem, split, history) and on the person's own
    page.

## Non-goals

- No automatic adjustment of a colour per theme and no contrast warning: if a colour is hard to see in a theme, the
  person picks another (the user's decision).
- No person colours in budget, meal-planer, job-tracking or fitness (only the planner and chores were asked for).
- No palette restriction: the free colour picker stays.

## Anti-goals

- Two different colours for one person across the apps (the reason calendar colours lose to the person's).
- Text that gets unreadable because of a colour: text never sits directly on a person colour unless its colour is
  chosen by `textOn` (black/white, exists in the planner); otherwise the colour is only an edge, dot or circle.

## Constraints

- The hub is the only source of the colour. Apps get it through the people list (`family_hub_client.HubPerson.color`,
  exists) and store it with the person, as the planner does already.
- A person without a colour shows the hub's default `#64748b` (`DEFAULT_PERSON_COLOR`) everywhere.
- A person changing their colour at home gets a reissued login (hub PR #64), so the apps see it within their normal
  people refresh; no colour-specific freshness work beyond extending the existing "differs from the login → refresh"
  check where it is cheap.
- WCAG AA stays: text on the circle uses `textOn`; a coloured edge or dot is decoration (`aria-hidden`), the name is
  always written.
- One PR per repo, Conventional titles; the user merges.

## Approaches

1. **The hub's colour, carried by each app's people sync (picked).** The hub already sends it; the planner stores it;
   family-chore adds a column and fills it at sync. One source, one colour everywhere.
2. **A colour setting per app.** Rejected: it lets the colours diverge, against the intent.
3. **Apps ask the hub for colours at render time.** Rejected: the apps already keep a local people copy for exactly
   this; another call per page adds a failure point for nothing.

## Decided parts of the how

### Hub
- Settings page: a colour input ("Meine Farbe" / "My colour") beside the theme select, saving via `PATCH /api/me`
  `{color}` (exists; reissues the login). Same serialized-save pattern as the theme.

### Planner
- Effective colour of a calendar: `person_id ? person.color ?? DEFAULT : calendar.color ?? family_color`.
  Applied in the backend's calendar answer (or wherever `color` is resolved today) so every view agrees.
- Calendar settings: for a calendar with a person, no colour input; instead the person's colour shown as a swatch with
  "Farbe von <Name>" (set in the hub). The colour input and reset stay for calendars without a person.
- Stored `color` values of person calendars are kept in the DB (unused) so switching a calendar back to "Familie"
  restores its old colour; no migration.
- Event look unchanged (my call after the builder check): the time grid already draws a 6px left stripe per calendar
  the event is in (`Stripes` in `EventBlock.tsx`), so a shared appointment shows every person's colour; agenda dots and
  month dots stay. family-chore copies that sign (6px edge), not the other way round. Checked in all three themes.

### family-chore
- `users.color` (String 7, nullable) filled by `hub_people._apply` from `person.color`; exposed in the public user
  schema as `color` (null → the frontend uses `#64748b`).
- A small shared `PersonAvatar` (circle, initial, `textOn` text) and a `personColor(user)` helper; task cards
  (`ITEM_CARD` users in TasksTab, the user's own dashboard) get a 6px left edge in the assignee's colour via inline
  style (the planner's stripe width);
  unassigned tasks keep the neutral edge.
- Places: family dashboard TasksTab (group heading bar + cards), ClaimModal, RedeemTab, SplitRedeemModal, HistoryTab
  (dot by the name), UserDashboard (own cards + avatar in the header).

## Left to the builder

- Exact edge width and radius blending with the existing card styles; swatch layout in planner settings.
- Whether the admin pages (user management, analytics, heatmap) get the dot: allowed if trivial, not required.
- Screenshots of the hub Settings, planner wall/week and chore dashboard in all three themes go into each PR.
