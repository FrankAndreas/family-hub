# Family survey: small yes / no / maybe polls within the family (2026-12-13)

Worked out with Andreas in chat on 2026-12-13. Points marked **(my call)** were settled by Claude; the rest Andreas
decided. The app lives in a new repo, `family-survey`; this spec sits in family-hub with the other suite-wide specs and
is copied into the new repo's `docs/superpowers/specs/` when it is created.

## Why

The family wants to ask each other quick questions such as "what shall we do this weekend?" or, for a vacation, "fly?
beach? mountains?", and collect the answers in one place instead of in a chat thread. Weekend plans come up every
week, so the same survey is sent again and again, and the author wants to see how preferences move over time.
Vacation planning uses the same survey to narrow things down.

## What it is

A new family app with the hub's login, like budget, chore, jobs, meal planner, planner and inventory:

- Anyone the hub lets into the app can **create a survey**: a title and a list of **items**. Each item is answered
  **yes / maybe / no**. A single question is a survey with one item.
- The author picks **who takes part**, from the people the hub lets into the app. The author may include themselves.
- Participants find open surveys **on the app's start page**. There are no notifications.
- A participant picks an answer per item and presses **Submit**. Until the author closes the survey, they can come
  back, change their answers and submit again. The last submit counts. Unsubmitted choices count for nothing.
- While it is open, the author sees **who has submitted and who hasn't**.
- **Only the author sees results.** They show each person's answers by name **(my call: it's a family, and "Lena said
  no to the beach" is the useful part; Andreas agreed)**.
- **The author closes** the survey. After that nothing can change, and it leaves the participants' start pages.
- **Send again:** the author can send a closed survey again, as often as they like. Each send is a **round** with its
  own answers, and the results compare the rounds side by side.

## Goals

1. Create, answer, close and send again, as above, on a phone first (the tile opens from the hub on a phone), also
   usable on a laptop.
2. The comparison across rounds: items as rows, rounds as columns, yes·maybe·no counts per cell; a cell opens the names.
3. The same look, login and behaviour as the peers: family theme (Aurora, Hell, Pastell), person colours, German first
   and English per person (the hub's language), "⌂ Hub" link, the hub's renewal, logins from outside via Cloudflare
   Access.
4. Deployed like the peers: Docker images on GHCR, CI, nightly `scripts/nas-update.sh` on the NAS, a hub tile.

## Non-goals

- Notifications of any kind (mail, push, badges in the hub).
- Showing results to anyone but the author, including the participants and parents who aren't the author.
- Other answer types: free text, numbers, ranking, dates. Only yes / maybe / no per item.
- Comments on answers, a chat, anonymous surveys.
- Deadlines or automatic closing; scheduled or automatic weekly rounds. The author sends again by hand.
- Templates, copying another person's survey, transferring a survey to another author.
- Charts beyond the comparison table. This could come later if the table gets too long.

## Anti-goals (a failure even if it works)

- Anyone except the author seeing another person's answers, whether through the page, the API or an error message.
  That includes a participant reading the results endpoint directly and a parent who isn't the author.
- Someone who isn't a participant of a round seeing that it exists: its title, its items or who's in it.
- A submitted answer silently lost or changed: by a later edit of the items, by closing, or by "send again".
- Needing the hub to be changed. The app plugs in as the peers do; the hub only gets a tile.
- Real names in the public repo (tests and docs use placeholder names, as the peers do).

## Approaches considered

1. **A new repo like the peers (chosen).** FastAPI + SQLite, React + Vite + Tailwind, `family-hub-client`, the theme
   package, its own images, CI and tile. It behaves like its peers (outside logins, renewal, app access), updates on
   its own schedule, and can't break the hub's login. Costs one more repo and container pair, mostly copied.
2. **Inside family-hub, like the wall view.** No new container, but the hub is the family's login and people service
   that every app depends on. Every survey change would redeploy the login, and it breaks "one tile, one app".
   Rejected.
3. **A plain HTML/JS app behind a Caddy gate, like Brick Tidy or the chat.** Lighter tooling, but the participant
   picker needs the app's people list, so it would need `family-hub-client` anyway. That's half of option 1 on a
   different stack. Rejected.

## Design

### Template

Start from **family-inventory**, the newest hub-login peer (from 2026-12-05). It already has outside logins through
Cloudflare, the hub people refresh, the "forced refresh" guard, CSRF header, renewal, theme and person colours, the
DE/EN setup, the e2e set-up, CI and NAS scripts. Copy its skeleton, drop the inventory's domain code, and keep its
`auth.py`, `hub.py`, `hub_people.py`, `errors.py`, `database*.py`, migrations set-up, frontend shell (`AuthContext`,
`api.ts`, `hubAddress.ts`, `i18n.ts`, theme hook), Dockerfiles, nginx config and scripts. Where the planner or another
peer has a fix the inventory lacks, take the newer one. Comments that reference an inventory review date stay as they
are.

- Hub app key **`survey`**; frontend CSRF value `survey`.
- German name **"Umfragen"**, English **"Surveys"**; icon 🗳️ for the tile **(my call)**.
- Port **8092** (8088 brick gate, 8089 inventory, 8090 planner, 8091 chat are taken) **(my call)**.
- Address `umfragen.local.<domain>` at home **(my call)**. Outside: the code supports Cloudflare logins as the
  inventory does. Whether the tunnel gets a route is Andreas's decision on the NAS (README_DOCKER.md explains both).

### People

As in the peers: a `people` table keyed by hub id, with name, role, theme, colour and language following the hub, and
`is_active` False for someone the hub no longer lists. Everyone the hub lets into the app may create surveys and be
picked, children included. There are no parent-only parts in v1 (no settings page) **(my call)**.

A person who loses access keeps their rows. Their submitted answers stay in the author's results with their name. In
an open round they show as "no longer in the app" instead of "hasn't submitted" **(my call)**. They can't be picked
for new rounds.

### Data

- **survey**: id, author (person), title, created.
- **item**: id, survey. The identity that links an item across rounds.
- **round**: id, survey, number (1, 2, ...), opened, closed (null while open). At most one open round per survey
  (enforced in the database, e.g. a partial unique index).
- **round_item**: round, item, position, text, changed (null until reworded while open), previous_text. The wording is
  kept per round, so an older round keeps its wording when a later one fixes a typo.
- **round_participant**: round, person.
- **submission**: round, person, submitted (time of the last submit).
- **answer**: round, item, person, value (`yes` | `maybe` | `no`). Written only by a submit, which replaces the
  person's answers for that round in one transaction.

### Rules

- **Creating** a survey creates round 1 and opens it at once. It needs a title, at least one item, and at least one
  participant. Item texts in a round are non-empty and unique (trimmed, case-insensitive) **(my call)**. Limits:
  title up to 120 characters, item up to 200, up to 30 items **(my call)**.
- **Submitting** needs an answer for every item of the round **(my call: keeps the counts comparable; "maybe" is
  there for undecided)**. Only participants of an open round can submit.
- **Editing an open round**: the author may fix item wording and the title, add participants, and remove participants
  who haven't submitted **(my call: a typo right after sending is common; changing which items exist would invalidate
  submissions, so adding or removing items waits for the next round)**. A removed participant's draft disappears with
  them.
- **Rewording after submits (Andreas's choice):** allowed, and the participants are asked again. Each `round_item`
  keeps `changed` (time of its last wording change) and `previous_text` (the wording before it). For a participant
  whose last submit is older than an item's `changed`:
  - the survey shows under "Für dich offen" again, marked **"geändert, bitte prüfen"** instead of "abgeschickt";
  - on the answer page, the changed item is highlighted and says so in the text: "Geändert, vorher: «Strand»". Their
    earlier answer stays selected;
  - their earlier answers keep counting until they submit again. Re-submitting (with or without changing the answer)
    clears the mark.
  
  In the author's results, an answer given before the item's wording changed is marked "answered the old wording"
  until that person re-submits. The author's edit form says beforehand how many people have already answered the
  item they're rewording. Changing only the title doesn't ask anyone again **(my call)**. Several rewordings keep
  only the latest `previous_text`: participants see what changed since the version before the last edit, which is
  enough for a typo or a rethink **(my call)**.
- **An author who loses access:** their open rounds stay open and on the participants' start pages, since only the
  author can close them. This is accepted: it's rare in a family, and giving the person access again in the hub lets
  them close or delete their surveys **(my call)**.
- **Closing**: author only. It sets `closed`. No changes afterwards, from anyone.
- **Send again**: only on a closed survey. It opens the next round with the previous round's items, in order, and its
  participants (minus anyone no longer active). Before sending, the author may edit wording, reorder, add and remove
  items, and change participants. Carried-over items keep their item id. New ones get a new id.
- **Deleting**: the author can delete a whole survey with all rounds and answers, after a confirmation. There is no
  bin **(my call: unlike the inventory, nothing here is worth restoring)**.

### Who sees what (server-enforced)

| | Author | Participant of the open round | Anyone else |
| --- | --- | --- | --- |
| Survey on the start page | always, under "My surveys" | while the round is open | never |
| Title, items, author's name | yes | yes (current round only) | 404 |
| Who's in the round, who submitted | yes | no **(my call)** | 404 |
| Own answers | yes | yes, while open | – |
| Others' answers, counts, comparison | yes | never | never |

Requests for something a person may not see answer **404**, not 403, so they don't reveal that it exists **(my call)**.
A participant whose round is closed gets a "this survey is closed" page from the link. Tests cover every row of this
table.

### Pages

Phone first. The look follows the family theme roles, as the peers do.

**Start page** (`/`):

```
Umfragen                                    ⌂ Hub
─────────────────────────────────────────────────
Für dich offen
  Wochenende 20. Dez        von Papa    ● neu
  Ferien Sommer             von Mama    ✓ abgeschickt
  Ausflug Sonntag           von Lena    ! geändert, bitte prüfen
─────────────────────────────────────────────────
Meine Umfragen                        [+ Neue Umfrage]
  Wochenende                Runde 3 · 2 von 4 ✓   offen
  Ferien Sommer             Runde 1 · 4 von 4 ✓   offen
  Geburtstag Oma            Runde 1               geschlossen
```

"Für dich offen" lists the open rounds the person is in, marked new (not submitted), submitted, or "geändert, bitte prüfen" (an item
was reworded after their submit). "Meine Umfragen"
lists the person's own surveys, open ones first. A survey the author is also a participant in shows in both lists.
When both lists are empty, it shows a friendly empty state with the "Neue Umfrage" button.

**Answer** (`/s/:id`): the title, the author, the items, each with three large buttons (Ja / Vielleicht / Nein, colour
and icon, not colour alone), and Submit. After submitting: "Abgeschickt. Du kannst deine Antworten ändern, bis
<Autor> die Umfrage schliesst." The buttons stay usable for a change and a new submit. Leaving with unsubmitted
changes asks first **(my call)**.

**Create / edit / send again** (`/new`, `/s/:id/edit`, `/s/:id/again`): one form. Title, the item list (add, remove,
reorder, edit), and the participants as name chips with person colours (the author included, unticked by default
**(my call)**). In edit mode for an open round, the parts that can't change are disabled with a hint.

**Results** (`/s/:id/results`, author only):

- The current round on top. While it's open: who has submitted, who hasn't (names), plus Close and Edit. When it's
  closed: Send again.
- The comparison table: items as rows (latest wording), rounds as columns (number and date), cells as yes·maybe·no
  counts, "–" where the item wasn't in that round. Tapping a cell shows the names per answer. On a phone the table
  scrolls sideways with the item column fixed, newest round on the right and scrolled into view.
- Within a round, answers of a participant who hadn't submitted when it closed simply aren't there. The round header
  shows "3 of 4 submitted".
- Delete survey at the bottom.

### API (sketch)

All behind the hub login dependency, as in the peers; changes need the CSRF header.

- `GET /api/me`: the person (name, colour, theme, language), as in the peers.
- `GET /api/people`: who can be picked (active people of the app).
- `GET /api/home`: both start page lists.
- `POST /api/surveys`, `DELETE /api/surveys/{id}`.
- `GET /api/surveys/{id}`: the participant view (current round's items and own answers) or, for the author,
  additionally participants and submission status.
- `PATCH /api/surveys/{id}/round`: edit the open round, within the rules above.
- `POST /api/surveys/{id}/round/close`, `POST /api/surveys/{id}/rounds` (send again).
- `PUT /api/surveys/{id}/answers`: submit.
- `GET /api/surveys/{id}/results`: author only, all rounds.

### Language and texts

German first, English per person, as in the peers. Dates in the person's language, Europe/Zurich. Swiss German
spelling ("schliesst"), as in the peers.

### Testing

- Backend: pytest with `FakeHub`, as the peers do. Every rule above and every row of the visibility table, including a
  participant calling the results endpoint, a non-participant guessing ids, a closed round refusing submits and edits,
  send again keeping item ids, and a submit replacing answers atomically.
- Frontend: vitest for the form logic and the comparison table (missing items, wording changes).
- e2e: Playwright as in the inventory, covering one survey through two rounds with two people, and both themes.

### Deploy

- New public repo `FrankAndreas/family-survey`, CI like the inventory's (lint, types, tests, e2e, images to GHCR, PR
  title check), Dependabot with auto-merge as in the peers.
- `docker-compose.yml` with backend and frontend (nginx) on port 8092, SQLite in `./data`, `scripts/nas-update.sh` and
  `deploy-nas.sh` as in the inventory.
- README and README_DOCKER.md: the hub tile (`app_key=survey`, icon, who may use it), the DSM reverse proxy entry
  (including the WebSocket header note only if needed), outside access as an option, backups of `./data`.
- family-hub: no code change. The README's list of apps gets a line.

## Left to the builder

- Exact layout, wording and icons within the family look; how the comparison cell popover looks.
- API shapes and status codes beyond the sketch (keeping 404 for the invisible).
- Whether to reorder items by drag or by up/down buttons (up/down is fine on a phone).
- Migration tooling, as in the inventory.
- Setting up the NAS (tile, reverse proxy, optional tunnel route) is for Andreas, following README_DOCKER.md.
