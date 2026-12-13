# Family survey Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A new family app, `family-survey` ("Umfragen"), for yes / maybe / no surveys with rounds, behind the hub's
login. Only the author sees results.

**Architecture:** A new repo at `~/work/family-survey`, copied from `~/work/family-inventory` (the newest hub-login
peer). The inventory's things, bin, budget and attachments code is dropped. Its login, people refresh, theme, DE/EN,
CI and NAS scripts are kept. The survey rules live in one HTTP-free module (`surveys.py`). Who may see what lives in
`visibility.py`. The routes sit in `surveys_api.py`. The frontend has four pages: Home, Answer, Form, Results.

**Tech Stack:** FastAPI, SQLAlchemy, Alembic, SQLite, `family-hub-client`, pytest; React 19, Vite, Tailwind,
`family-hub-theme` 1.1.1, i18next, vitest, Playwright; Docker, nginx, GitHub Actions, GHCR.

**Spec:** `~/work/family-hub/docs/superpowers/specs/2026-12-13-family-survey-design.md` (copied into the new repo in
Task 1). Read it before every task. Its "Rules" and "Who sees what" sections are the source of truth.

## Global Constraints

- Hub app key `survey`; CSRF header `X-Requested-With: survey`; port `8092`; images
  `ghcr.io/frankandreas/family-survey-backend` / `-frontend`; tile icon 🗳️; name "Umfragen" / "Surveys".
- Answer values are exactly `yes`, `maybe`, `no`.
- Limits: title ≤ 120 characters, item ≤ 200, ≤ 30 items, ≥ 1 item, ≥ 1 participant. Texts are trimmed. Item texts
  in one round must be unique (case-insensitive) and not empty.
- Something the viewer may not see answers **404** (`not_found`), never 403.
- Survey ids are uuid4 strings (as inventory `Thing.id`). Person ids are the app's own `users.id`.
- German first, English per person. Every text goes in both `frontend/src/locales/de.ts` and `en.ts`
  (`check-texts` fails otherwise). Swiss spelling ("schliesst"), no ß.
- No real names in code, tests or docs: test people are `Admin`, `Lena`, `Tim`, `Mia`.
- Colours only through theme roles (`check-colors` fails otherwise). Yes / maybe / no use icon + text, not colour
  alone.
- Keep the template's comment style (why, not what).
- PR titles use conventional prefixes (`feat:`, `fix:`, `chore:`, `docs:`). CI rejects others.

## Review Focus

1. **Author closes while a participant is submitting:** the submit answers 409 `round_closed`. The answer page shows
   "closed meanwhile" and keeps the choices on screen. Test in Task 3, UI in Task 6.
2. **Survey deleted, or participant removed, while the answer page is open:** the submit gets 404, and the page says
   the survey is no longer there instead of a generic error. Test in Task 4, UI in Task 6.
3. **Whitespace-only, padded, or same-but-for-case item texts:** trimmed, then rejected as `item_empty` /
   `items_duplicate`. Limits count code points, the same in backend and frontend, so the form never accepts what the API refuses. Test in Task 3.
4. **Double-tap on Submit:** two identical submits leave one submission and one set of answers. Test in Task 3; the
   button is disabled while sending (Task 6).
5. **A participant loses hub access after submitting:** their answers stay in the results with their name. In the
   open round they show as "no longer in the app" and aren't counted as "hasn't submitted". Test in Task 4.

---

## File structure (new repo `~/work/family-survey`)

| File | Responsibility |
| --- | --- |
| `backend/app/models.py` | `User` (inventory's, plus `color`), `Survey`, `Item`, `Round`, `RoundItem`, `RoundParticipant`, `Submission`, `Answer`, `AnswerValue` |
| `backend/app/migrations/versions/0001_surveys.py` | All tables in one migration |
| `backend/app/surveys.py` | Survey rules, no HTTP. Raises `errors.Refused` subclasses |
| `backend/app/visibility.py` | `load_for(db, survey_id, viewer) -> Access` (404 rules) |
| `backend/app/schemas.py` | Pydantic in/out models |
| `backend/app/surveys_api.py` | Routes |
| `backend/app/users_api.py` | Kept: `/api/config`, `/api/me` (adds `color`), `/api/users` (active people, with colour) |
| `tests/test_surveys.py`, `tests/test_rewording.py`, `tests/test_visibility.py`, `tests/test_api.py` | Backend tests |
| `frontend/src/pages/{Home,Answer,SurveyForm,Results,NoAccess}.tsx` | Pages |
| `frontend/src/components/{AnswerButtons,PeoplePicker,ItemListEditor,ComparisonTable}.tsx` | Components |
| `frontend/src/surveys.ts` | API calls with types from `apiSchema.ts` |
| `frontend/src/comparison.ts` | Pure: results → table rows / cells |
| `frontend/src/surveyForm.ts` | Pure: form state → request body, validation |
| `e2e/tests/{survey,visibility,phone,axe}.spec.ts` | Browser tests |

---

### Task 1: Skeleton from the inventory

**Files:**
- Create: `~/work/family-survey/` as a copy of the tracked files of `~/work/family-inventory` (`git ls-files`, so no
  `venv`, `node_modules`, `data`).
- Delete: `backend/app/{attachments,attachments_api,bin,bin_api,budget,budget_api,budget_import,budget_links,files,search,things,things_api,visibility}.py`,
  the inventory's migrations, `tests/{fake_budget,test_attachments,test_bin,test_budget_import,test_budget_links,test_search,test_things,test_visibility}.py`,
  the inventory pages, components and `*.ts` helpers that belong to things, budget or bin, `e2e/fake-budget.mjs`,
  `e2e/tests/{budget,things,visibility}.spec.ts`, `docs/` (replaced by this spec and plan).
- Modify: everything that says `inventory` (app key, CSRF value, compose service and image names, port `8089` →
  `8092`, page titles, README headings, `pyproject.toml`, `package.json` names, CI image names, `.env.example`,
  `.deploy.env.example`, `scripts/*.sh`), `tests/conftest.py` (drop `family_budget`, `fresh_purge_clock`,
  `change_route` stays), `tests/helpers.py` (`CSRF = {"X-Requested-With": "survey"}`).
- Modify: `backend/app/models.py` — keep `UserRole`, `User`; add `color = Column(String(7))` to `User`. Take it from
  `HubPerson.color` in `hub_people._apply`, and include it in the forced-refresh look check in `auth._resolve`, as the
  planner does (`~/work/family-planner/backend/app/auth.py`, the `seen = (person.theme, person.color)` part).
- Create: `backend/app/migrations/versions/0001_surveys.py` with only `users` for now (Task 2 adds the rest to the same
  file; nothing is deployed yet).
- Frontend: `Home.tsx` becomes an empty page with the heading "Umfragen" and the `⌂ Hub` link through the kept
  `Layout`. Routes: `/` only, `*` → `/`.

**Interfaces:**
- Produces: `auth.get_viewer` → `auth.Viewer(user: models.User, outside: bool)`; `models.User` with `id, hub_id, name,
  role, language, theme, color, is_active`; `errors.NotFound / Forbidden / Conflict / Refused(code, **params)`;
  `tests/helpers.py`: `login(client, name) -> headers`, `bearer`, `CSRF`, `OUTSIDE`, `ADMIN`; the
  `family_hub` fixture with `.add(name, role)`.

- [ ] **Step 1:** Copy the tracked files, `git init`, add the spec and this plan under `docs/superpowers/specs|plans/`.
- [ ] **Step 2:** Delete and rename as listed. `grep -rni inventory --exclude-dir=node_modules .` shows only
  intended mentions, e.g. "copied from family-inventory" in the README.
- [ ] **Step 3: Write the failing test** `tests/test_hub_login.py::test_me_has_color`: `family_hub.add("Lena",
  "CHILD", color="#e11d48")` (check `FakeHub.add`'s keyword for colour in `family_hub_client/fake.py`), then
  `GET /api/me` → `json()["color"] == "#e11d48"`.
- [ ] **Step 4:** Run `venv/bin/pytest tests/test_hub_login.py -v`. Expected: FAIL (no `color`).
- [ ] **Step 5:** Add `color` to model, migration, `hub_people._apply`, `auth._resolve` look check, `/api/me`.
- [ ] **Step 6:** Set up `venv` from `backend/requirements.txt` + `tests/requirements.txt`, then run
  `venv/bin/pytest` (all kept tests). In `frontend/`: `npm ci && npm run lint && npm test && npm run build`. In
  `e2e/`: `npm ci`, with only `axe.spec.ts` and `phone.spec.ts` left, adapted to the empty home page. Expected: all
  green.
- [ ] **Step 7: Commit** `chore: skeleton from family-inventory (hub login, theme, CI)`.

### Task 2: Data model

**Files:**
- Modify: `backend/app/models.py`, `backend/app/migrations/versions/0001_surveys.py`
- Test: `tests/test_migrations.py` (kept), `tests/test_models.py`

**Interfaces:**
- Produces (SQLAlchemy, table names in brackets):
  - `AnswerValue(str, Enum)`: `YES="yes"`, `MAYBE="maybe"`, `NO="no"`
  - `Survey` [surveys]: `id: str` (uuid4), `author_id → users.id`, `title: String(120)`, `created_at`;
    relationships `author`, `items`, `rounds` (ordered by `number`, cascade delete-orphan)
  - `Item` [items]: `id: int`, `survey_id`
  - `Round` [rounds]: `id: int`, `survey_id`, `number: int`, `opened_at`, `closed_at: DateTime | None`;
    `UniqueConstraint(survey_id, number)`; a partial unique index `ix_one_open_round` on `survey_id` where
    `closed_at IS NULL`; relationships `items` (RoundItem, ordered by `position`), `participants`, `submissions`,
    `answers`
  - `RoundItem` [round_items]: `round_id`, `item_id` (composite PK), `position: int`, `text: String(200)`,
    `changed_at: DateTime | None`, `previous_text: String(200) | None`
  - `RoundParticipant` [round_participants]: `round_id`, `user_id` (composite PK)
  - `Submission` [submissions]: `round_id`, `user_id` (composite PK), `submitted_at`
  - `Answer` [answers]: `round_id`, `item_id`, `user_id` (composite PK), `value: Enum(AnswerValue)`
  - All child tables use `ON DELETE CASCADE` from `surveys` / `rounds`, and the ORM cascades as well.

- [ ] **Step 1: Write the failing tests** in `tests/test_models.py`:
  `test_second_open_round_is_refused_by_the_database` (two `Round`s with `closed_at=None` for one survey →
  `IntegrityError` on flush), `test_deleting_a_survey_deletes_everything` (survey with one round, an item, a
  participant, a submission and an answer; delete → all six tables empty).
- [ ] **Step 2:** Run `venv/bin/pytest tests/test_models.py -v`. Expected: FAIL (no models).
- [ ] **Step 3:** Add the models and the same tables in `0001_surveys.py`.
- [ ] **Step 4:** Run `venv/bin/pytest tests/test_models.py tests/test_migrations.py -v`. Expected: PASS.
  `test_migrations` compares the migration with the models.
- [ ] **Step 5: Commit** `feat: survey tables`.

### Task 3: Survey rules

**Files:**
- Create: `backend/app/surveys.py`
- Test: `tests/test_surveys.py`, `tests/test_rewording.py`

**Interfaces:**
- Consumes: Task 2 models; `errors.*`; `timeutil.utcnow()`.
- Produces (all take a `Session`, flush but don't commit; the route commits):
  - `@dataclass ItemText(item_id: int | None, text: str)`
  - `create_survey(db, author: User, title: str, items: list[str], participant_ids: list[int]) -> Survey` (round 1,
    open)
  - `current_round(survey: Survey) -> Round` (highest `number`)
  - `edit_open_round(db, survey, *, title: str | None = None, items: list[ItemText] | None = None, add_ids:
    list[int] = (), remove_ids: list[int] = ()) -> Round`
  - `close_round(db, survey) -> Round`
  - `send_again(db, survey, title: str, items: list[ItemText], participant_ids: list[int]) -> Round`
  - `submit(db, survey, person: User, answers: dict[int, AnswerValue]) -> Submission`
  - `needs_check(round: Round, user_id: int) -> bool`: they submitted, and some `RoundItem.changed_at >
    submission.submitted_at`
  - `old_wording(round: Round, user_id: int, item_id: int) -> bool`: same comparison for one item
  - `default_participants(survey) -> list[User]`: the last round's active participants (for the "send again" form)
  - The author check is **not** here. `visibility` does it (Task 4), so these functions trust their caller.
- Error codes (`Refused` subclass → status): `title_empty`, `title_too_long`, `items_missing`, `item_empty`,
  `item_too_long`, `too_many_items`, `items_duplicate`, `participants_missing`, `unknown_person` (an id that isn't an
  active user), `unknown_item` (an `item_id` not of this survey) → 400 `Refused`; `round_closed`, `round_open`, `items_fixed_while_open`, `participant_has_submitted`,
  `answers_incomplete` → 409 `Conflict`. `answers_incomplete` also covers an `item_id` that isn't in the round.

- [ ] **Step 1: Write the failing tests** in `tests/test_surveys.py` (people come from `family_hub.add` + `login`, so
  that `users` rows exist; a small helper `user(db, name) -> User`):
  - `test_create_opens_round_one`: round `number == 1`, `closed_at is None`, items in the given order, the
    participants as given, the author may be among them.
  - `test_texts_are_trimmed_and_checked` (parametrised): `"  "` title → `title_empty`; 121 chars → `title_too_long`;
    `[]` → `items_missing`; `["Zoo", " "]` → `item_empty`; 201-char item → `item_too_long`; 31 items →
    `too_many_items`; `["Zoo", " zoo "]` → `items_duplicate`; `[]` participants → `participants_missing`; an inactive
    or unknown id → `unknown_person`. Also `"ä" * 120` as a title passes (limits count Python `len()`, i.e. code points; the frontend counts the
    same way with `[...text].length`).
  - `test_submit_needs_every_item`: missing item → `answers_incomplete`; foreign item id → `answers_incomplete`.
  - `test_submit_replaces_earlier_answers`: submit `{zoo: yes}`, then `{zoo: no}` → one `Answer` with `no`, one
    `Submission`, with `submitted_at` moved (use the `now` fixture).
  - `test_double_submit_is_harmless`: the same submit twice → one submission, one answer per item.
  - `test_only_participants_submit`: a non-participant → `NotFound("not_found")`. Whether the participant may see the
    survey is checked in Task 4, but `submit` refuses as well, as a second guard.
  - `test_closed_round_refuses_everything`: after `close_round`, `submit`, `edit_open_round` and `close_round` →
    `round_closed`.
  - `test_send_again_needs_a_closed_round`: on an open round → `round_open`.
  - `test_send_again_carries_items`: items `[ItemText(zoo.id, "Zoo"), ItemText(None, "Kino")]` → round 2 with the
    same `item_id` for Zoo, a new `Item` for Kino; round 1's `RoundItem` texts unchanged.
  - `test_send_again_rewording_keeps_round_one_text`: `ItemText(zoo.id, "Tierpark")` → round 1 still "Zoo".
  - `test_send_again_unknown_item_id`: an `item_id` of another survey → `unknown_item`.
  - `test_default_participants_skip_inactive`: a participant the hub no longer lists isn't in
    `default_participants`.
  - `test_edit_open_round_cannot_change_which_items`: `items` with a missing or a new `item_id` →
    `items_fixed_while_open`.
  - `test_remove_participant_who_submitted`: → `participant_has_submitted`; one who hasn't is removed.
  - `test_add_participant_while_open`: added, and listed in the round.
- [ ] **Step 2: Write the failing tests** in `tests/test_rewording.py` (use the `now` fixture to order the times):
  - `test_rewording_after_submit_asks_again`: Lena submits at 12:00, the author rewords "Strand" → "Berge" at 12:05 →
    `RoundItem.previous_text == "Strand"`, `changed_at == 12:05`, `needs_check(round, lena) is True`,
    `old_wording(round, lena, item) is True`; Lena's answer is still there.
  - `test_resubmit_clears_the_mark`: Lena submits again at 12:10 with the same answers → `needs_check` False.
  - `test_rewording_before_any_submit_marks_nobody`: Tim never submitted → `needs_check(round, tim) is False`.
  - `test_same_text_is_no_rewording`: `"Strand "` (trimmed equal) → `changed_at` stays `None`.
  - `test_title_change_asks_nobody`: only `title` changed → no `changed_at` set, `needs_check` False.
  - `test_two_rewordings_keep_the_latest_previous_text`: "Strand" → "Meer" → "Berge" → `previous_text == "Meer"`.
- [ ] **Step 3:** Run `venv/bin/pytest tests/test_surveys.py tests/test_rewording.py -v`. Expected: FAIL (no module).
- [ ] **Step 4:** Implement `backend/app/surveys.py`. Validate in one helper `_clean(title, texts) -> (str,
  list[str])` used by create, edit and send-again. `submit` deletes the person's answers for the round and writes the
  new ones in the same flush, then upserts the `Submission`.
- [ ] **Step 5:** Run the same command. Expected: PASS.
- [ ] **Step 6: Commit** `feat: survey rules (rounds, submit, rewording)`.

### Task 4: Who sees what, and the API

**Files:**
- Create: `backend/app/visibility.py`, `backend/app/surveys_api.py`; modify `backend/app/schemas.py`,
  `backend/app/main.py` (include the router), `backend/app/users_api.py` (`/api/users` with `color`, active only)
- Test: `tests/test_visibility.py`, `tests/test_api.py`

**Interfaces:**
- Consumes: Task 3 functions; `auth.get_viewer`.
- Produces:
  - `visibility.Access(survey: Survey, is_author: bool, is_participant: bool)`
  - `visibility.load_for(db, survey_id: str, viewer: Viewer) -> Access`: `NotFound("not_found")` unless the viewer
    is the author, or a participant of the **current** round while it is **open**. Also 404 for a malformed id.
  - `visibility.load_as_author(db, survey_id, viewer) -> Survey`: `NotFound` for everyone else, including
    participants.
  - Routes (all `Depends(auth.get_viewer)`, commit on success):
    - `GET /api/home` → `HomeOut{to_answer: [ToAnswer{id, title, author: PersonOut, round: int, status:
      "new"|"submitted"|"check"}], mine: [Mine{id, title, round: int, open: bool, submitted: int, total: int}]}`.
      `to_answer`: open current rounds the viewer is in, newest first. `mine`: open first, then by last
      `opened_at`, newest first. `total` counts active participants plus inactive ones who submitted.
    - `GET /api/surveys/{id}` → `SurveyView{id, title, author: PersonOut, is_author: bool, is_participant: bool, round: RoundView{number,
      opened_at, closed_at, items: [RoundItemOut{item_id, text, changed_at, previous_text,
      changed_since_my_submit: bool}]}, my_answers: dict[int, AnswerValue] | None, my_submitted_at: datetime | None,
      participants: [ParticipantOut{person: PersonOut, active: bool, submitted: bool, needs_check: bool}] | None
      (author only), default_participants: list[int] | None (author only)}`
    - `POST /api/surveys` body `SurveyIn{title, items: list[str], participants: list[int]}` → 201 `{id}`
    - `PATCH /api/surveys/{id}/round` body `RoundEditIn{title?: str, items?: list[ItemTextIn{item_id: int, text}],
      add?: list[int], remove?: list[int]}` → `SurveyView` (author)
    - `POST /api/surveys/{id}/round/close` → `SurveyView` (author)
    - `POST /api/surveys/{id}/rounds` body `AgainIn{title, items: list[ItemTextIn{item_id: int | None, text}],
      participants: list[int]}` → `SurveyView` (author)
    - `PUT /api/surveys/{id}/answers` body `AnswersIn{answers: list[{item_id: int, value: AnswerValue}]}` →
      `SurveyView` (participant)
    - `DELETE /api/surveys/{id}` → 204 (author)
    - `GET /api/surveys/{id}/results` → `ResultsOut{rounds: [RoundResult{number, opened_at, closed_at, submitted:
      int, total: int, items: [{item_id, text}], answers: [{person: PersonOut, item_id, value, old_wording:
      bool}]}]}` (author), rounds in ascending order
    - `PersonOut{id, name, color}` everywhere. Never e-mail, role, theme or language of others.
  - After schema changes run `scripts/api-types.sh`, so `frontend/openapi.json` and `src/apiSchema.ts` stay current.

- [ ] **Step 1: Write the failing tests** in `tests/test_visibility.py`: one test per row and column of the spec's
  "Who sees what" table, through HTTP. Setup: Admin is the author; Lena is a participant; Tim is not.
  - `test_outsider_gets_404_everywhere` (parametrised over every route above, including changes with `CSRF`): Tim → 404.
  - `test_participant_cannot_see_results_or_participants`: Lena → `/results` 404; `GET /surveys/{id}` has
    `participants is None` and `default_participants is None`; `PATCH`, `close`, `rounds`, `DELETE` → 404.
  - `test_participant_loses_sight_when_closed`: after closing, Lena → `GET` 404; `/api/home` `to_answer` empty.
  - `test_past_participant_not_in_new_round`: round 2 without Lena → Lena `GET` 404 and not in her home.
  - `test_author_who_is_participant`: Admin is in both `to_answer` and `mine`, and `GET` shows `is_author` and
    `is_participant` both true.
  - `test_malformed_id_is_404`: `GET /api/surveys/not-a-uuid` → 404, not 422.
  - `test_results_never_leak_private_fields`: the results JSON has no `email`, `role`, `theme`, `language` keys anywhere
    (walk the JSON).
- [ ] **Step 2: Write the failing tests** in `tests/test_api.py`:
  - `test_home_statuses`: Lena `new` → submit → `submitted` → the author rewords → `check`.
  - `test_mine_counts`: 2 participants, 1 submitted → `submitted == 1, total == 2`; after one participant loses hub
    access without having submitted → `total == 1`. If the inactive one had submitted → still counted.
  - `test_participant_lost_access_after_submitting` (Review Focus 5): the results still list their answer with
    their name; `participants` shows them `active False, submitted True`.
  - `test_submit_after_close_is_409` (Review Focus 1): `round_closed`.
  - `test_submit_after_delete_or_removal_is_404` (Review Focus 2).
  - `test_changes_need_the_csrf_header_with_cookie`: as the inventory's change-header tests, with the cookie and
    without `CSRF` → 403 `csrf`.
  - `test_outside_login_works`: via `OUTSIDE` + the Cloudflare token as in `tests/test_outside_login.py` → home
    answers 200.
  - `test_results_compare_rounds`: two rounds (round 2 adds "Kino" and rewords "Zoo" → "Tierpark") →
    `rounds[0].items` has "Zoo", `rounds[1].items` has "Tierpark" with the same `item_id`, and "Kino" only in
    round 2.
- [ ] **Step 3:** Run `venv/bin/pytest tests/test_visibility.py tests/test_api.py -v`. Expected: FAIL.
- [ ] **Step 4:** Implement `visibility.py`, the schemas and `surveys_api.py`. Validate the id format in
  `load_for` (uuid parse) so that it gives 404, not 422.
- [ ] **Step 5:** Run `venv/bin/pytest` (whole suite) and `scripts/api-types.sh`. Expected: PASS, and the snapshot
  is written.
- [ ] **Step 6: Commit** `feat: survey API with author-only results`.

### Task 5: Frontend — start page and data layer

**Files:**
- Create: `frontend/src/surveys.ts`, `frontend/src/pages/Home.tsx` (replace), texts in `locales/de.ts`, `en.ts`
- Test: `frontend/src/surveys.test.ts`, `frontend/src/pages/Home.test.tsx`

**Interfaces:**
- Consumes: `apiSchema.ts` (generated), `api.ts` (kept axios instance; export it as `api` if the template doesn't).
- Produces in `surveys.ts`: `getHome(): Promise<HomeOut>`, `getSurvey(id): Promise<SurveyView>`,
  `createSurvey(body: SurveyIn): Promise<string>`, `editRound(id, body: RoundEditIn): Promise<SurveyView>`,
  `closeRound(id)`, `sendAgain(id, body: AgainIn)`, `submitAnswers(id, answers: Record<number, AnswerValue>)`,
  `deleteSurvey(id)`, `getResults(id): Promise<ResultsOut>`, `getPeople(): Promise<PersonOut[]>`; plus
  `errorCode(e: unknown): string | null` (the `detail` code of an axios error).

- [ ] **Step 1: Write the failing tests:** `surveys.test.ts::submitAnswers sends a list` (the request body is `{answers:
  [{item_id: 1, value: 'yes'}]}`; mock axios as `api.test.ts` does). `Home.test.tsx`: with a mocked `getHome` →
  "Für dich offen" shows the title, "von Admin" and the status text for `new` / `submitted` / `check` ("neu",
  "abgeschickt", "geändert, bitte prüfen"); "Meine Umfragen" shows "Runde 3 · 2 von 4" and "offen" / "geschlossen";
  with both lists empty → the empty state and the "Neue Umfrage" button.
- [ ] **Step 2:** Run `npm test`. Expected: FAIL.
- [ ] **Step 3:** Implement. A `to_answer` row links to `/s/:id`; a `mine` row links to `/s/:id/results`. Route
  `/s/:id` etc. are added to `App.tsx` here, pointing to placeholder pages that Tasks 6 to 8 fill.
- [ ] **Step 4:** Run `npm test && npm run lint`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: start page`.

### Task 6: Frontend — answer page

**Files:**
- Create: `frontend/src/pages/Answer.tsx`, `frontend/src/components/AnswerButtons.tsx`
- Test: `frontend/src/pages/Answer.test.tsx`

**Interfaces:**
- Consumes: `getSurvey`, `submitAnswers`, `errorCode`.
- Produces: `<AnswerButtons value: AnswerValue | null onChange(v) itemText: string />`. Three buttons Ja / Vielleicht
  / Nein, each with an icon and `aria-pressed`, ≥ 48 px high.

- [ ] **Step 1: Write the failing tests:**
  - `Submit is disabled until every item has an answer`.
  - `after submit shows "Abgeschickt. Du kannst deine Antworten ändern, bis Admin die Umfrage schliesst."` and keeps
    the buttons usable.
  - `a changed item is highlighted and says "Geändert, vorher: «Strand»"` when `changed_since_my_submit` is true.
    The earlier answer stays selected.
  - `Submit is disabled while sending` (Review Focus 4).
  - `409 round_closed shows "Inzwischen geschlossen" and keeps the choices` (Review Focus 1).
  - `404 shows "Diese Umfrage gibt es nicht mehr"` on load and on submit (Review Focus 2).
  - `leaving with unsent changes asks first` (react-router `useBlocker`, plus `beforeunload`).
  - `the author is sent to results`: when `is_author` and not a participant, it navigates to `/s/:id/results`. When
    they are a participant, the answer page shows a link "Ergebnis ansehen".
- [ ] **Step 2:** Run `npm test`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `npm test && npm run lint`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: answer page`.

### Task 7: Frontend — create, edit, send again

**Files:**
- Create: `frontend/src/pages/SurveyForm.tsx`, `frontend/src/components/{ItemListEditor,PeoplePicker}.tsx`,
  `frontend/src/surveyForm.ts`
- Test: `frontend/src/surveyForm.test.ts`, `frontend/src/pages/SurveyForm.test.tsx`

**Interfaces:**
- Produces in `surveyForm.ts`:
  - `type Mode = 'new' | 'edit' | 'again'`
  - `type FormItem = { key: string; itemId: number | null; text: string }` (`key` for React, stable while editing)
  - `type FormState = { title: string; items: FormItem[]; participants: number[] }`
  - `initialState(mode, view?: SurveyView): FormState`. For `new`: one empty item, participants `[]` (the author
    unticked). For `edit` / `again`: from the view; `again` takes `view.default_participants`.
  - `validate(state): string[]` (error codes, the same names as the backend's).
  - `toBody(mode, state, view?)`: `SurveyIn | RoundEditIn | AgainIn`. For `edit`: `title` and `items` only when
    changed; `add` / `remove` as the difference from `view.participants`.
  - `answeredCount(view, itemId): number`: how many have submitted, for the "already answered" hint.

- [ ] **Step 1: Write the failing tests** (`surveyForm.test.ts`): `initialState('again')` uses
  `default_participants` and keeps `itemId`s; `validate` flags empty, duplicate (case and space-insensitive) and
  over-long items, 31 items, no participants; `toBody('edit')` sends only what changed and the participant
  difference; `toBody('again')` keeps `item_id: null` for new items.
- [ ] **Step 2: Write the failing tests** (`SurveyForm.test.tsx`): in `edit` mode, "add item", "remove item" and
  reorder are disabled, with the hint "Neue oder entfernte Punkte gelten ab der nächsten Runde"; a participant who
  submitted can't be unticked; rewording an item that 2 people answered shows "2 haben schon geantwortet. Sie werden
  gebeten, nochmals zu prüfen."; the people chips show the person colour as a dot next to the name.
- [ ] **Step 3:** Run `npm test`. Expected: FAIL.
- [ ] **Step 4:** Implement. Reorder with up/down buttons. Routes: `/new`, `/s/:id/edit`, `/s/:id/again`. Saving goes
  to `/s/:id/results`.
- [ ] **Step 5:** Run `npm test && npm run lint`. Expected: PASS.
- [ ] **Step 6: Commit** `feat: survey form (new, edit, send again)`.

### Task 8: Frontend — results and comparison

**Files:**
- Create: `frontend/src/pages/Results.tsx`, `frontend/src/components/ComparisonTable.tsx`, `frontend/src/comparison.ts`
- Test: `frontend/src/comparison.test.ts`, `frontend/src/pages/Results.test.tsx`

**Interfaces:**
- Produces in `comparison.ts`:
  - `type Cell = { yes: PersonOut[]; maybe: PersonOut[]; no: PersonOut[]; oldWording: PersonOut[] } | null` (`null`:
    the item wasn't in that round)
  - `type Row = { itemId: number; text: string; cells: Cell[] }` (`text`: the newest wording; `cells` in round order)
  - `buildRows(results: ResultsOut): Row[]`. Row order: the items of the newest round in its order, then items that
    appear only in older rounds, by their last round, newest first, and within that by position.

- [ ] **Step 1: Write the failing tests** (`comparison.test.ts`): an item missing in round 1 → `cells[0] === null`;
  a reworded item → one row with the newest text; an item dropped in round 3 → after the round-3 items, with
  `cells[2] === null`; `oldWording` lists the people whose answer predates the rewording; names sorted by name.
- [ ] **Step 2: Write the failing tests** (`Results.test.tsx`): open round → the lists "abgeschickt" / "noch offen"
  (names), "nicht mehr in der App" for inactive people; buttons "Schliessen" and "Bearbeiten". Closed → "Nochmals
  senden". Cells show `3·1·0`, and tapping one opens the names per answer. "Löschen" asks for confirmation, then
  goes home. The header shows "3 von 4 abgeschickt".
- [ ] **Step 3:** Run `npm test`. Expected: FAIL.
- [ ] **Step 4:** Implement. On a phone the table scrolls sideways with a sticky item column. On load it scrolls to
  the newest round, on the right.
- [ ] **Step 5:** Run `npm test && npm run lint`. Expected: PASS.
- [ ] **Step 6: Commit** `feat: results with round comparison`.

### Task 9: Browser tests, docs, deploy files

**Files:**
- Create: `e2e/tests/survey.spec.ts`, `e2e/tests/visibility.spec.ts`; adapt `e2e/tests/{phone,axe}.spec.ts`,
  `e2e/tests/helpers.ts`
- Modify: `README.md`, `README_DOCKER.md`, `docker-compose.yml`, `.env.example`

- [ ] **Step 1: Write** `survey.spec.ts`: Admin creates "Wochenende" (Zoo, Kino) for Lena and Tim → Lena answers and
  submits → Admin sees "1 von 2", rewords Zoo → Tierpark → Lena sees "geändert, bitte prüfen", re-submits → Admin
  closes → Lena's home is empty → Admin sends again with a new item "Baden" → Lena and Tim answer → Admin closes, and
  the comparison shows two columns, "–" for Baden in round 1. Run once with theme `aurora` and once with `light`.
- [ ] **Step 2: Write** `visibility.spec.ts`: Tim (not a participant) opening `/s/:id` sees "gibt es nicht", and
  Lena opening `/s/:id/results` sees the same.
- [ ] **Step 3:** Adapt `phone.spec.ts` (375 px: home, answer and results without horizontal page scroll; the table
  scrolls inside itself) and `axe.spec.ts` (home, answer, form, results).
- [ ] **Step 4:** Run `cd e2e && npx playwright test`. Expected: all pass.
- [ ] **Step 5:** Docs: README (what it is, dev set-up, tests). README_DOCKER.md, adapted from the inventory's: port
  8092, the hub tile (`app_key=survey`, 🗳️, "Umfragen", who may use it), the DSM reverse proxy entry
  `umfragen.local.<domain>`, outside access through Cloudflare as an option, backups of `./data`.
- [ ] **Step 6:** Run the whole suite: `venv/bin/pytest && (cd frontend && npm run lint && npm test && npm run build)
  && (cd e2e && npx playwright test)`. Expected: all green.
- [ ] **Step 7: Commit** `test: browser tests; docs: set-up and NAS`.

### Task 10: Publish

Outward-facing: **ask Andreas before creating the GitHub repo.**

- [ ] **Step 1:** After Andreas's OK, `gh repo create FrankAndreas/family-survey --public --source . --push` with
  `main` holding only the skeleton commit (Task 1). Push Tasks 2–9 on branch `feat/surveys` and open a PR titled
  `feat: family surveys with rounds and author-only results`. Set up the same repo settings and secrets as the
  inventory (GHCR publishing, Dependabot). Check `gh api repos/FrankAndreas/family-inventory` and its Actions secrets
  list for what's needed, and tell Andreas which secrets they must add by hand.
- [ ] **Step 2:** Watch CI until green (`gh pr checks --watch`), and fix what fails.
- [ ] **Step 3:** In family-hub, on branch `docs/survey-app`: add a line for the app in README's app list. Open a
  PR `docs: family survey app`.
- [ ] **Step 4:** Tell Andreas what's left on the NAS: the hub tile, the folder with compose + `.env`, the DSM proxy
  entry, `nas-update.sh` in the scheduler, and optionally the tunnel route.
