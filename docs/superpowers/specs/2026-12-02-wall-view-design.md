# Wall view: calendar, clock & weather, photos, night mode (family-hub#18)

## Why

The family planner moved its wall-display features to the hub (planner spec F-11 photos, F-12 dashboard, F-13 night
mode). An iPad hangs on the wall (about 5 years old, entry-level, landscape, saved to the home screen from Safari);
later a Raspberry Pi with a 1920 × 1080 touch screen running Chromium in kiosk mode. Whoever walks past should see,
without touching anything, what's on today and tomorrow, the time and the weather, and family photos.

## What it is

A hub page at **`/wall`**: view-only, no login, home only. It rotates by itself through three screens:

1. **Calendar: today and tomorrow.** Two big columns ("Heute · Mi 2.12." | "Morgen · Do 3.12."), all-day entries
   first, then timed ones with their start time, each marked by the person's colour (the calendar's colour from the
   planner). Readable from 2–3 m. When a day has more than fits, the last line says "+ 3 weitere" instead of the
   text getting smaller.
2. **Clock & weather.** Large time and date (24 h, Monday-first week, the hub's default language), current weather
   (icon, temperature) and the next 3 days (icon, max/min, chance of rain).
3. **Photos.** A run of a few photos, one at a time, full screen (letterboxed, not cropped), in random order from the
   photo folder and all its subfolders.

```
┌──────────────────────────────────────────────┐
│ Heute · Mi 2.12.          Morgen · Do 3.12.      08:41 │
│ ● 07:30 Schwimmen         ● ganztags Ausflug           │
│ ● 16:00 Zahnarzt          ● 18:00 Elternabend          │
│ ● 19:00 Training            + 2 weitere                │
└──────────────────────────────────────────────┘
```

- A **small clock** sits in a corner of the calendar and photo screens.
- **A tap holds** the current screen for a few minutes (setting), then the rotation goes on.
- **Night mode**: between two times (e.g. 22:00–06:30) the rotation stops and the screen goes dim (only a dim clock
  on black) or black (setting). A tap wakes it for 2 minutes.
- A screen with nothing to show drops out of the rotation: no planner configured or reachable, no photos, no location
  set. The clock & weather screen always stays (without the weather part if there is none).
- **Reloads once a night** so a new version reaches the wall (as the planner's wall does).
- The wall's **theme** is a family setting (no person is logged in), as the planner's `wall_theme`.

## Goals, non-goals, anti-goals

- Goals: the three screens and night mode above, on the old iPad and the Pi without app changes; parents set it up
  in the hub's settings.
- Non-goals: app tiles or anything to tap through to (the wall is view-only); events from other apps (chores, menu:
  family-hub#71); a week or month view (the planner's `/display` has those); editing anything.
- Anti-goals: an iPad that stutters or runs hot (heavy animations, big DOM, full-size camera files); the screen
  calling Open-Meteo or the planner itself; precise coordinates leaving the NAS; photos, event titles or anything else
  reachable from outside.

## Constraints

- Keep it light: few animations (at most a short opacity fade between screens), a small DOM, images scaled to screen
  size. Test on the iPad's actual Safari.
- Touch targets ≥ 48 px (there are few: the whole screen is the tap target).
- No login to look; nothing on it may need a login (the planner's `/display` already shows the same event titles
  without one).
- Home only: every `/api/wall/*` answers 403 through the Cloudflare tunnel (`auth.require_home`).

## Approaches considered

1. **The hub backend gathers everything** (picked). The page talks only to the hub. The backend asks the planner for
   events (its existing no-login, home-only `GET /api/events` and `GET /api/calendars`, so the planner needs no
   change), Open-Meteo for the weather, and reads the photo folder; it caches all three. Extra apps (#71) plug in here.
2. **The page calls the planner and Open-Meteo itself.** Ruled out: the coordinates would leave the NAS from every
   screen, the old iPad would do more work, and the planner would need CORS.
3. **Embed the planner's `/display` in a frame.** Ruled out: the picked calendar screen is a big today/tomorrow view,
   not the planner's week; and the planner forbids framing (`frame-ancestors 'none'`).

For the photos: **resize in the hub** (picked) rather than serve Synology's own thumbnails (`@eaDir/…/
SYNOPHOTO_THUMB_XL.jpg`). Those work only on a Synology that has indexed the folder, new photos wait for DSM, and it
can't be tested off the NAS.

## How

### Configuration (environment, `config.Settings`)

- `PLANNER_URL`: the planner's address as the hub's backend reaches it (e.g. `http://<NAS_IP>:8090`); empty =
  no calendar screen. http allowed (it's inside the NAS). *(Builder's call)* The planner answers only the names in
  its `ALLOWED_HOSTS` (DNS-rebinding guard), so the NAS IP must be on that list too: a small docs change in
  family-planner's README_DOCKER.md (`ALLOWED_HOSTS=kalender.local.<domain>,<NAS_IP>`). An IP can't be rebound, so
  this keeps the guard. A 400 `bad_host` from the planner is logged by the hub as a hint to this setting.
- `WALL_HOSTS`: the names `/api/wall/*` answers under (comma-separated, e.g. `home.local.<domain>`); empty = any.
  *(Builder's call, as the planner's `ALLOWED_HOSTS`)* These are the hub's first endpoints that give out photos and
  event titles without a login, so a web page opened at home must not reach them by pointing a name of its own at the
  NAS (DNS rebinding). The check covers `/api/wall/*` only, so the apps that ask the hub by IP (`/api/session`) are
  untouched. A warning at startup when the photo or planner screen is on and `WALL_HOSTS` is empty.
- `PHOTO_DIR`: the folder inside the container (compose mounts the NAS folder read-only, e.g.
  `/volume1/photo/Familie/Rahmen:/photos:ro`); empty = no photo screen.
- Both documented in `docker-compose.yml` and README_DOCKER.md.

### Settings (database, parents, at home)

A new one-row table `wall_settings` (Alembic migration 0010), edited in Einstellungen in a new "Wand" section for
parents at home (as the apps section):

| Field | Default |
|-------|---------|
| latitude, longitude (rounded to 2 decimals, ~1 km, when saved) | empty = no weather |
| calendar seconds / clock seconds / seconds per photo / photos per round | 30 / 15 / 8 / 4 |
| hold minutes after a tap | 3 |
| night from / night to (HH:MM; both empty = no night mode) | 22:00 / 06:30 |
| night style: dim or black | dim |
| wall theme (aurora, light, pastel) | the default theme |

`GET/PUT /api/wall/settings` for parents (`require_parent`, at home); bounds checked (e.g. seconds 5–600).

### Backend: `/api/wall/*`, no login, home only

- `GET /api/wall/config`: the settings the page needs (durations, night, theme, language = `DEFAULT_LANGUAGE`) and
  which screens have content.
- `GET /api/wall/events`: today and tomorrow (the hub's `TZ`), from the planner's `/api/events?from=&to=` and
  `/api/calendars`, cached **10 minutes**. Trimmed to what the wall shows: title, start, end, all-day, colours (one per
  calendar the event is in); no location or description. Planner down: the last good answer while it's for the same
  days, else an error, and the page drops the screen. Timeouts short (a few seconds).
- `GET /api/wall/weather`: Open-Meteo forecast for the rounded coordinates (current temperature and weather code;
  daily code, max, min, precipitation probability for today + 3 days; `timezone=auto`), cached **30 minutes**. On a
  failure the last good answer for up to 6 hours, then none. Uses `urllib.request` like `mailer.py`/`cloudflare.py`.
- `GET /api/wall/photos`: a list of opaque photo ids (no paths or file names), shuffled. The folder is scanned
  recursively at most every 10 minutes; skips hidden files and folders, `@eaDir`, `#recycle`, `#snapshot`; takes
  `.jpg .jpeg .png .webp .heic .heif` (videos and others skipped). An id is a hash of the relative path.
- `GET /api/wall/photos/{id}`: the photo scaled to fit 1920 × 1440, EXIF orientation applied, all metadata dropped
  (no GPS), JPEG ~q80. An unknown id is 404; a path is never taken from the request. Made with Pillow (+
  `pillow-heif` for iPhone HEIC) and cached in `data/photo-cache/` keyed by path, size and modification time; the
  cache is held under ~500 MB by dropping the least recently used. `Cache-Control` lets the browser keep a photo a day.
  A file that can't be read is skipped (logged once, without its path beyond the relative one).

### Frontend: `/wall` in the existing React app

- Routed outside `AuthProvider`'s login gate (like `/logout`), lazy-loaded as its own chunk so the wall doesn't load
  the settings pages, and the rest of the hub doesn't load the wall.
- Rotation as a small state machine (pure function of settings, available screens and time; unit-tested): calendar →
  clock & weather → N photos → … Night mode and holding come before the rotation.
- Polls `config` and `events` every 5 minutes, `weather` every 30, the photo list every 30; the next photo is
  preloaded during the current one. Today/tomorrow switch at midnight without a reload.
- Copies the planner's `useNightlyReload` (reload once the next day, after it has checked that the hub answers).
- Weather icons: an emoji or a small inline SVG set mapped from WMO weather codes (no icon font, no extra requests).
- Texts in `locales/de.ts` and `en.ts`.

### Tests

- Backend (pytest): home-only refusals and `WALL_HOSTS` refusals for every `/api/wall/*` (and none elsewhere); events trimmed, cached and surviving a planner
  outage (fake planner); weather parsed, cached, rounded coordinates in the request (fake Open-Meteo); photos: recursive
  scan, skipped folders/types, ids not leaking paths, unknown id 404, scaling and metadata stripped, cache reuse;
  settings: parents only, at home, bounds.
- Frontend (vitest): the rotation and night/hold logic, the "+ n weitere" overflow.
- Browser (Playwright): `/wall` without a login shows the rotation; tap holds; night mode.
- By hand: the iPad's Safari from the home screen, and Chromium at 1920 × 1080.

### Docs

README (what the wall is), README_DOCKER.md (`PLANNER_URL`, `WALL_HOSTS`, `PHOTO_DIR` and the read-only mount,
the planner's `ALLOWED_HOSTS` needing the NAS IP, iPad set-up: add
`https://home.local.<domain>/wall` to the home screen, Auto-Lock "Never", Guided Access to keep it on the page).

## Left to the builder

The exact layout, font sizes and colours within the theme; how many events fit per day on each screen; the weather
icon set; how the cache size is measured; error-logging details.
