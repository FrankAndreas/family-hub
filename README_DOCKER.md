# Running family-hub on a Synology NAS (or any Docker system)

The hub runs as two containers from images on GitHub Container Registry (GHCR):

- **backend** (`ghcr.io/frankandreas/family-hub/backend`): the API, with the SQLite database and the key that signs
  the logins in `./data`
- **frontend** (`ghcr.io/frankandreas/family-hub/frontend`): nginx serving the start page on port 8080 inside the
  container, forwarding `/api` and `/.well-known/jwks.json` to the backend

It sits next to the other family apps on one NAS (budget 8081, job tracking 8082, meal planner 8085, hub **8086**, family chat **8087**, Brick Tidy **8088**).

## Prerequisites

- A Synology NAS with **Container Manager** (Docker) and SSH access (**Control Panel → Terminal & SNMP**).
- The `*.local.<domain>` DNS record and wildcard certificate from family-budget-dashboard (its README_DOCKER.md,
  "HTTPS at home"). The hub's cookie needs HTTPS.
- For logins from outside: the Cloudflare Tunnel and Cloudflare Access the other apps already use.

## Installation

1. **Choose the user the hub runs as.** Reuse the DSM user of the other family apps and look up its IDs: `id <user>`
   (e.g. `uid=1031 gid=100`).
2. **Prepare the folder.** Create `/volume1/docker/family-hub`, upload `docker-compose.yml` into it **renamed to
   `compose.yaml`**, and create the data folder, owned by that user:
   ```bash
   cd /volume1/docker/family-hub
   sudo mkdir -p data
   sudo chown -R 1031:100 data    # the IDs from step 1, or 999:999
   sudo chmod 700 data            # the PIN hashes and the signing key: for the hub only
   ```
3. **Create `.env`** (see `.env.example` for all settings):
   ```bash
   printf 'PUID=1031\nPGID=100\nPORT=8086\nCOOKIE_DOMAIN=local.<domain>\n' | sudo tee .env
   sudo chmod 600 .env
   ```
   There is no `SECRET_KEY`: the backend makes its signing key on the first start and keeps it in
   `data/signing-key.pem`.
4. **Start** it:
   ```bash
   sudo docker-compose pull
   sudo docker-compose up -d
   ```

### At home: HTTPS and the cookie

1. **Control Panel → Login Portal → Advanced → Reverse Proxy → Create**: source HTTPS, `home.local.<domain>`, port 443,
   **Enable HSTS**; destination HTTP, `localhost`, port 8086.
2. **Control Panel → Security → Certificate → Settings**: pick the `*.local.<domain>` certificate for the new entry.
3. `COOKIE_DOMAIN=local.<domain>` in `.env` (step 3 above): the login then counts for every app at
   `*.local.<domain>`, and browsers never send it to the outside addresses.

   It also names the hub: the login, the names on the login screen, "Forgot PIN", the confirmation links and the wall
   answer at home only under `local.<domain>` and the names below it, the host of `HUB_PUBLIC_URL`, the names in
   `WALL_HOSTS`, IP addresses (`http://<NAS_IP>:8086`) and `localhost`. A web page opened at home that points a name of
   its own at the NAS (DNS rebinding) gets `400 bad_host`. Another name you open the hub under (e.g.
   `http://diskstation:8086`) goes into `ALLOWED_HOSTS` in `.env`, comma-separated and exact:
   `ALLOWED_HOSTS=diskstation`. The backend logs each refused name (`sudo docker logs hub-backend 2>&1 | grep
   "isn't the hub's"`). With none of these set, no name is refused, and the backend warns at the start. The apps,
   the gates and the health check ask the hub under its container name: they are never refused.
4. Open `https://home.local.<domain>` and save it to the home screen of the iPad and the phones.

**Cookies another app at `*.local.<domain>` can't plant.** Every app under `local.<domain>` may set cookies for the
whole domain, the hub's address included. The hub's own cookies therefore have names a browser takes only from the
hub's address itself: `__Host-hub_manage` (managing), `__Host-hub_device` (a browser somebody logged in with, which
wrong PINs from elsewhere don't lock) and `__Host-hub_renew_tried` (on an app's address, set by the gate's answer).
The login, `hub_session`, keeps its name, as the apps read it: an app can set it only to a login it has itself (it
gets the token of whoever uses it), which can log a browser into somebody else's account but never manages the hub.
When this version first runs:
- people who manage the hub (parents) see "Log in again to change this" once and type their PIN; the login itself
  stays;
- a browser known under the old `hub_device` stays known: the hub moves it to the new name at its next login, but
  only if the person logging in used that browser before;
- with `COOKIE_INSECURE=1` (plain http, development only) the names stay the old ones, as browsers refuse `__Host-`
  there.

### First login

On an empty database the backend creates the parent **Admin** with a random 4-digit PIN, printed once in its log:

```bash
sudo docker logs hub-backend 2>&1 | grep "INITIAL PIN"
```

Log in as `Admin`, then in **Einstellungen**:
- change the PIN and rename Admin;
- add the family under **Personen**, with e-mail addresses for whoever logs in from outside;
- add the apps under **Apps**: home address (`https://budget.local.<domain>`), and an outside address only for apps
  with a tunnel route. An app that uses the family login also gets its **app key** (as in the app's own guide, e.g.
  `budget`) and the people who may use it: only they see its tile and get in.

To choose the first PIN yourself, set `INITIAL_ADMIN_PIN=1234` in `.env` before the first start.

Each parent changes only their own PIN and details; parents set the children's PINs. Logins from before an update to
this rule may show "Log in again to change this" once: managing needs a second cookie that only the hub gets.

### Forgot PIN: reset by e-mail

With these in `.env`, the login screen offers **Forgot PIN?** for people with an e-mail address. The hub mails a link
that works once, for 30 minutes, at home only:

- `RESEND_API_KEY`: an API key from [Resend](https://resend.com) (the same account as family-job-tracking's reminders
  works), allowed to send from your domain;
- `MAIL_FROM`: the sender, e.g. `Familien-Hub <hub@<domain>>`;
- `HUB_PUBLIC_URL`: the hub's address at home, `https://home.local.<domain>`.

Without all three, there's no **Forgot PIN?** (the backend's log says so when it starts: "Mails: off"). A
`HUB_PUBLIC_URL` without `https://` (plain http only for `localhost`) stops the backend at the start, with the reason in its log. The last resort, also for people without an address, is a link printed
on the NAS:

```bash
sudo docker exec hub-backend hub reset-pin <name>
```

An e-mail address someone enters counts only once the person opens the link mailed to it (24 hours, at home): until
then it shows as "waiting for confirmation" and is neither the Cloudflare login nor the way back in. Addresses from
before this rule stay as they were. Without the mail settings, or when the mail is lost, print the link on the NAS:

```bash
sudo docker exec hub-backend hub confirm-email <name>
```

### From outside: Cloudflare Tunnel and Access

**Only through the Cloudflare tunnel, never a port forward.** The hub tells home from outside by the header
`Cf-Connecting-Ip`, which Cloudflare sets on everything through the tunnel. A router port forward to the NAS or the DSM
reverse proxy brings requests without it: they would count as at home, with the PIN login and managing people.

Same setup as the other apps' outside access (family-job-tracking's README_DOCKER.md). Cloudflare renames dashboard
menus from time to time.

1. **Tunnel route.** **Zero Trust → Networks → Connectors → Cloudflare Tunnels** → the NAS's tunnel →
   **Published application routes → Add**: subdomain `home`, your domain, service `HTTP`, URL `<NAS_IP>:8086`.
2. **Access application.** **Access controls → Applications**: add `home.<domain>` to the family application, or make
   one with the family's e-mail policy. Note its **Application Audience (AUD) Tag**.
3. **`.env`**: `CF_TEAM_DOMAIN=<team>.cloudflareaccess.com` and `CF_AUDIENCE=<the AUD tag>`. When apps pass their
   visitors' Cloudflare tokens to the hub, add their applications' AUD tags too, comma-separated. Then
   `sudo docker-compose up -d`.
4. **Each app's tile** (Settings → Apps → the app → "Cloudflare Access: the AUD tag of this app's application"): with
   its own application's tag there, the hub takes a Cloudflare login for that app only when Cloudflare made it for that
   application, so a login leaked from another family app or the hub gets nowhere. Optional; without it any tag in
   `CF_AUDIENCE` counts. Only with one Access application per app: tiles sharing one application gain nothing.

An app stays home-only when the tunnel has no route for it (like family-budget-dashboard). Give such an app no
outside address in the hub.

### The wall

`https://home.local.<domain>/wall` is the screen on the wall: today's and tomorrow's events from the planner,
today's chores and the menu, clock and weather, and photos, in turn; dimmed or black at night. It needs no login and answers at home only. Parents set
the place for the weather, how long each screen shows, the night and the wall's theme in Einstellungen → Wand.

1. **Calendar**: `PLANNER_URL=http://<NAS_IP>:8090` in `.env` (the planner's port). The planner answers only the names
   in its `ALLOWED_HOSTS`, so add the NAS IP there too, in the planner's `.env`:
   `ALLOWED_HOSTS=kalender.local.<domain>,<NAS_IP>`. Without it the calendar screen stays away and the hub's log says
   so.
2. **Chores and menu** (either or both): in `.env`, `CHORES_URL=http://<NAS_IP>:8080` (the chore app's port),
   `MEALS_URL=http://<NAS_IP>:8085` (the meal planner's) and `WALL_KEY`, a key made with `openssl rand -hex 32`. Put the
   same `WALL_KEY` into the `.env` of both apps and restart them: they give the chores' names and the meals only to who
   has it, and only at home. An app that is down, or has another key, is left out, and the hub's log says so.
3. **Photos**: in `.env`, set `PHOTO_FOLDER` to the folder on the NAS (e.g. a Synology Photos shared album's folder
   `/volume1/photo/Familie/Rahmen`; the hub can only read it). Empty: no photos. Subfolders count; Synology's
   `@eaDir`, `#recycle` and `#snapshot` don't. The hub keeps scaled copies in
   `data/photo-cache/` (at most ~500 MB). The backend's user (PUID) needs read access to the folder.
   A photo of more than 64 megapixels isn't shown (the log names it once): some formats are decoded whole, and that
   would take more memory than the NAS can spare. Phones' usual modes (up to 48) and most cameras (up to 61) stay
   below; photos from Samsung's 108 and 200 megapixel modes and from medium-format cameras (100 and more) are skipped.
4. **Only under the hub's name**: `WALL_HOSTS=home.local.<domain>`. The wall shows photos and events without a login,
   so a web page opened at home mustn't reach them under a name of its own (DNS rebinding). The backend warns at the
   start while it's empty.
5. Restart: `sudo docker compose up -d`.

**The iPad** (landscape): open `https://home.local.<domain>/wall` in Safari, Share → *Add to Home Screen*, and start it
from there. Settings → Display & Brightness → Auto-Lock: *Never*; Accessibility → Guided Access on, then triple-click
in the wall to keep the iPad on it. **The Raspberry Pi**: Chromium in kiosk mode,
`chromium --kiosk https://home.local.<domain>/wall`. Both reload the wall once a night, so updates arrive by themselves.

### The family chat

An LLM chat on the Infomaniak AI API: [Open WebUI](https://github.com/open-webui/open-webui) behind a small gate
(Caddy) that asks the hub about every request. It's a tile on the hub and needs no login of its own: everyone lands in
their own Open WebUI account, at home and from outside. Who may use it is the tile's ticks, like every other app;
logging out of the hub (or a new PIN, or a deactivated person) ends the chat at once. The files are in `deploy/chat/`
of this repository; the comments in its `compose.yaml` say what each Open WebUI setting does.

**The Open WebUI admin can read everyone's chats** (and export them). That is Open WebUI's way and stays so: tell the
family.

Through Infomaniak: chat, document uploads (their embeddings), and images. Off: web search, text to speech (Infomaniak
has none), and for now speech to text: the microphone is off; audio files uploaded are not transcribed (the upload fails —
Infomaniak's transcription answers later, by batch, which Open WebUI can't use). The engine stays pointed at
Infomaniak, otherwise the bundled local Whisper would run on the NAS. Nothing runs a model on the NAS.

1. **The tile.** In the hub, Einstellungen → Apps → a new app "Chat": home address `https://chat.local.<domain>`,
   outside address `https://chat.<domain>`, app key `chat`, and **at first only yourself ticked** (step 5).
   `HUB_PUBLIC_URL` must be set in the hub's `.env` (the hub's address at home): without it, opening the chat without
   a hub login shows a plain "not logged in" instead of the hub's login.
2. **On the NAS.** Create `/volume1/docker/family-chat` and upload `compose.yaml`, `Caddyfile` and `.env.example` from
   `deploy/chat/` into it, the last **renamed to `.env`**. Fill it in: the Infomaniak token and product ID, `GATE_PORT`
   (8087), `HUB_INTERNAL_URL` (`http://<NAS_IP>:8086`), `HUB_PUBLIC_URL` and `CHAT_URL`. Then:
   ```bash
   cd /volume1/docker/family-chat
   sudo chmod 600 .env
   sudo docker-compose pull
   sudo docker-compose up -d
   ```
   Open WebUI has no port of its own; the gate is the only way in. Its image is large (~1.6 GB to download).
3. **At home** (DSM): **Control Panel → Login Portal → Advanced → Reverse Proxy → Create**: source HTTPS,
   `chat.local.<domain>`, port 443, **Enable HSTS**; destination HTTP, `localhost`, port 8087 (`GATE_PORT`).
   **Custom Header → Create → WebSocket** (Open WebUI streams its answers over a websocket). If long answers stop half
   way, **Advanced Settings → Proxy read timeout** up to e.g. 600 seconds. Certificate: the `*.local.<domain>` one.
4. **From outside** (Cloudflare): a tunnel route, subdomain `chat`, service `HTTP`, URL `<NAS_IP>:8087`; add
   `chat.<domain>` to the family Access application (or give it its own and put its AUD tag on the tile, see "From
   outside" above).
5. **Open the chat yourself first**, from the tile: Open WebUI makes its first account the admin. Then, in Open
   WebUI's Admin Settings, choose which models users may pick, and only then tick the others on the tile. Each
   person's first visit makes their account (named `person-<id>@<COOKIE_DOMAIN>`, shown with their hub name).

Open WebUI's settings in `compose.yaml` are defaults: what the admin saves in Admin Settings wins from then on. Its
data (accounts, chats, uploads) is in the Docker volume `family-chat_open-webui`, outside the folder: Hyper Backup
of `/volume1/docker` doesn't have it. To back it up, find it with `docker volume inspect family-chat_open-webui`, or
copy it into the chat's folder, where Hyper Backup picks it up (stop the chat first for a consistent copy; run it in
`/volume1/docker/family-chat`):
`sudo docker run --rm -v family-chat_open-webui:/data -v $PWD:/backup alpine tar czf /backup/chat-backup.tgz -C /data .`
The archive holds every chat and the chat's secret key: `sudo chmod 600 chat-backup.tgz` afterwards.

Updates are by hand: a new Open WebUI tag in `compose.yaml` (its release notes
first, and the user-mismatch check in the comments again), then `sudo docker-compose pull && sudo docker-compose up -d`.
Logs: `sudo docker logs chat-gate`, `sudo docker logs chat-open-webui`.

**Check once on the NAS** after setting it up (and after an Open WebUI update):

- [ ] A spoofed header is ignored: in the browser's developer tools (or a header extension), send
      `X-Hub-User: person-1@<COOKIE_DOMAIN>` while logged in as someone else; the chat stays that someone's.
- [ ] Open WebUI isn't reachable from the LAN: `curl http://<NAS_IP>:8080` from another computer fails, and no port
      but 8087 belongs to the chat (`sudo docker ps`).
- [ ] Someone not ticked on the tile sees a short text, "Kein Zugriff auf diese App.".
- [ ] Answers stream (word by word) at `chat.local.<domain>` and at `chat.<domain>`.
- [ ] Logging out in the hub: the chat stops answering at the next click; reload the page and the hub's login
      appears.
- [ ] **Shared browser**: on one iPad, A uses the chat, logs out of the hub, B logs in and opens the chat: it shows
      B's account, none of A's chats. On shared devices (the iPad), sign out in the chat itself (its sign-out also logs
      out of the hub and clears the chat's own login) or close the tab before handing it over.
- [ ] A PDF upload is answered from its content; an image is generated (both through Infomaniak).
- [ ] Both containers stay within their memory limits (`sudo docker stats --no-stream chat-gate chat-open-webui`:
      Open WebUI 1 GB, the gate 64 MB); raise them in `compose.yaml` if they don't.

### Brick Tidy

[Brick Tidy](https://github.com/FrankAndreas/brick-tidy), the LEGO clean-up assistant, behind the same kind of gate
as the chat: a tile on the hub, no login of its own, and each person sees it in their own hub theme. Who may use it is
the tile's ticks. Its projects are shared by everyone who may use it (Brick Tidy has no accounts). The gate also keeps
its AI keys (Infomaniak, Claude) to the family: without it, anyone who reaches Brick Tidy could use them. The files
are in `deploy/brick-tidy/` of this repository; Brick Tidy itself still runs without the hub (its README).

1. **The tile.** In the hub, Einstellungen → Apps → a new app "Brick Tidy", icon 🧱: home address
   `https://lego.local.<domain>`, outside address `https://lego.<domain>` (or none: home only), app key `bricks`, and
   the people who may use it ticked. `HUB_PUBLIC_URL` must be set in the hub's `.env`, as for the chat.
2. **On the NAS.** Brick Tidy's folder (`/volume1/docker/brick-tidy`, set up as in its `docs/deploy-nas.md`) keeps its
   `data` and `.env`. Upload `compose.yaml` and `Caddyfile` from `deploy/brick-tidy/` into it, replacing its own
   `compose.yaml`, and add the lines of `deploy/brick-tidy/.env.example` to its `.env` (`GATE_PORT=8088`,
   `HUB_INTERNAL_URL=http://<NAS_IP>:8086`). Then:
   ```bash
   cd /volume1/docker/brick-tidy
   sudo docker-compose up -d --remove-orphans
   ```
   If Brick Tidy runs as a **Container Manager project** under another name (its `docs/deploy-nas.md` offers that),
   stop and delete that project in Container Manager first (not the folder), or `docker-compose up` fails with
   "container name brick-tidy is already in use". The folder, `data` and `.env` stay.
   Brick Tidy no longer has a port of its own (its old 8080 is gone); the gate is the only way in. Its nightly update
   (`scripts/nas-update.sh` from its repo) keeps working: the service is still called `brick-tidy`.
3. **At home** (DSM): **Control Panel → Login Portal → Advanced → Reverse Proxy → Create**: source HTTPS,
   `lego.local.<domain>`, port 443, **Enable HSTS**; destination HTTP, `localhost`, port 8088. Certificate: the
   `*.local.<domain>` one. With HTTPS the app can also be installed on the phone's home screen.
4. **From outside** (optional, Cloudflare): a tunnel route, subdomain `lego`, service `HTTP`, URL `<NAS_IP>:8088`;
   add `lego.<domain>` to the family Access application, as for the chat.

Logs: `sudo docker logs bricks-gate`, `sudo docker logs brick-tidy`. Smoke test of the gate on any computer with
Docker: `deploy/brick-tidy/smoke/run.sh`.

**Check once on the NAS** after setting it up:

- [ ] Brick Tidy isn't reachable from the LAN: `curl http://<NAS_IP>:8080` from another computer fails.
- [ ] Someone not ticked on the tile sees "Kein Zugriff auf diese App.".
- [ ] It shows your hub theme and no theme picker; after changing your theme in the hub, a reload shows the new one.
- [ ] Taking a photo works (upload through the gate), at `lego.local.<domain>` and, if set up, at `lego.<domain>`.
- [ ] The gate stays within its memory limit (`sudo docker stats --no-stream bricks-gate`: 64 MB).

### Where the data is, and backups

`data/` holds the database `hub.db` and `signing-key.pem`; `.env` holds the settings and secrets (the Resend key).
Without the key, every login ends and the apps must fetch the new public key; without the database, the family's
people are gone.

- **Every night** `nas-update.sh` (below) copies the database to `db-backups/` when it changed since the last copy,
  and `signing-key.pem` when it is new. It keeps the newest 5 copies and every copy younger than 7 days.
- **On another disk**: `db-backups/` is on the same disk as the hub. Back up the whole folder
  `/volume1/docker/family-hub` (with `data/`, `db-backups/`, `.env` and `compose.yaml`) with **Hyper Backup** to a
  USB disk or another NAS, daily. Leave out `data/photo-cache/` (in the task's file filter): the wall's scaled photos,
  up to ~500 MB, that the hub makes again from the photo folder when they're missing.
- Keep every backup private: the PIN hashes in it fall to a brute force (4 digits), and the key signs logins for every
  app.
- **Someone deleted** (Einstellungen → Personen, once inactive) is gone from the hub at once, but not from the backups:
  from `db-backups/` once 5 newer copies exist and the last one with them is 7 days old, from Hyper Backup as its
  version settings say. Each app keeps what it holds about the person (hidden) until it's deleted there.

### Restoring everything (a new NAS, or a lost folder)

1. Install as above (steps 1–2), then put back `.env`, `compose.yaml` and `data/` from the Hyper Backup, owned by the
   hub's user (`sudo chown -R 1031:100 data`, `sudo chmod 700 data`).
2. Only `db-backups/` there: `sudo sh -c 'gunzip -c db-backups/hub-<newest>.sqlite.gz > data/hub.db'` and
   `sudo cp db-backups/signing-key.pem data/`, then the `chown` above.
3. `sudo docker-compose up -d`. Logins made before the backup still count (same key); people added after it are
   missing.

### Logs

`sudo docker logs hub-backend`. Docker keeps three files of 10 MB per container (`logging` in `compose.yaml`), so the
logs never fill the disk. The update script's own log is `logs/update.log`.

## Automatic updates

`scripts/nas-update.sh` backs up the database (above) and pulls the images. If there is a new one, or `compose.yaml`
names another one, it keeps the old images as `:previous`, stops the backend, makes the backup once more (so it holds
everything up to the stop), starts the new version and waits until the hub is healthy: the backend, and the frontend
that leads to it (`logs/update.log`). The hub is away for a few seconds to a minute.

**A stopped hub is started again.** On a quiet night (nothing new), and when the pull fails (no network, registry login), the
script still starts the hub if it finds it stopped, e.g. after a power cut. Whoever stops the hub on purpose (for a
restore, say) must switch the nightly task off first, or the next run starts it.

**A broken update is undone at once.** The hub is the login of every family app, so a version that doesn't get
healthy within 5 minutes is rolled back by the script: the previous images and the database from just before the
update come back. What someone changed in the hub since the backup is gone from it: usually the minutes of the update, but
after a cut-off update that is undone later, possibly days. A rollback also brings back an old PIN, a deactivated person
and logins that were ended with "Log out everywhere" (they count again), as well as a plain "Log out" (log out again);
check PINs and inactive people afterwards. The database as the new version left it is kept for a week as
`db-backups/undone-….gz`, and the message names it. The run still fails, so the mail below tells you; until a fixed version is published, every night tries again and rolls back
again.

**If undoing fails as well**, the script says `THE ROLLBACK FAILED TOO`, names the backup and leaves the backend stopped:
nobody can log in, but nothing writes to a database that may be wrong. It doesn't update again until you have put the
backup back: [Rolling back an update by hand](#rolling-back-an-update-by-hand).

**After a power cut during an update** the hub may be down. Once the NAS is up again, **run the script first** (or wait for
the next night): `sudo /volume1/docker/family-hub/nas-update.sh`. Before that, don't start the hub by hand and don't
change an image name in `compose.yaml`: the script could then take the wrong version for the right one, or undo what was
entered in the meantime. It finds out how far the update had come (`db-backups/UPDATE-….txt`):

- The new version was being started: the script starts it and waits for it. If it is healthy, it stays, with everything
  written since, also if that was days ago. Only if it isn't, the update is undone.
- The update was being undone: the script finishes that, whatever runs by then. Starting the hub by hand in between doesn't
  help: its database may be half put back.

Before the old database comes back, the one that is there is copied to `db-backups/undone-….gz` (kept for a week); if
that isn't possible, nothing is overwritten and the script stops with `THE ROLLBACK FAILED TOO`. After undoing, it ends
with "FAILED: An update was cut off … rolled back to the previous version, which is healthy", and the name of the copy:
the hub works then, and the next run tries the update again. The copy also holds what was entered since the power cut. If
there are several, the message says which is the newest; the others are from earlier tries. A copy `undone-….sqlite.gz`
is a backup like the others. `undone-….raw.gz` is the file of a damaged database as it was, with `….raw-wal.gz` and
`….raw-journal.gz` if there were such files: that one needs repairing first.

1. Copy `scripts/nas-update.sh` into `/volume1/docker/family-hub` and make it executable (or let
   `scripts/deploy-nas.sh` upload it):
   ```bash
   sudo chmod +x /volume1/docker/family-hub/nas-update.sh
   sudo /volume1/docker/family-hub/nas-update.sh     # should end with "Up to date" or "Update complete"
   ```
2. **Control Panel → Task Scheduler → Create → Scheduled Task → User-defined script**: user **root**, daily a few
   minutes apart from the other apps, command `bash /volume1/docker/family-hub/nas-update.sh`. Under **Task
   Settings**, tick **Send run details by email** and **Send run details only when the script terminates abnormally**
   (needs **Control Panel → Notification → Email** set up): then a failed or rolled-back update, a failed backup or a
   hub that isn't healthy sends you a mail.

To deploy right away from your computer:
```bash
cp .deploy.env.example .deploy.env   # once; then set NAS_HOST and NAS_DIR
scripts/deploy-nas.sh
```

It shows how the NAS's `nas-update.sh` and `compose.yaml` differ from this repository's files, replaces each only after
you confirm, and runs the update. The old compose file stays beside the new one as `compose.yaml.before-<time>`.

**Keep what is special about your installation in the NAS's `.env`** (ports, folders, keys): the script never copies or
shows that file. A change made by hand in `compose.yaml` shows up in the differences as a line with `-` and is gone once
you confirm; answer `N` to keep the file as it is. `--yes` asks nothing and leaves a `compose.yaml` that differs alone;
`--force` restarts the app even without a new version, e.g. after editing `.env`.

### Rolling back an update by hand

For a problem found later (the script already rolls back an update that doesn't get healthy), or when the script's own
rollback failed. First **disable the scheduled task**, otherwise the next night installs the same version again.

**Which backup?** The one made with that update: `sudo grep -E "Database backup:|Updating:" logs/update.log` lists them,
each update right after its backup. After a failed rollback the message names it. **Everything changed in the hub since then
is lost**: new people, PINs, tiles. Backups are kept for 7 days, and the newest 5 for longer. Then:

```bash
cd /volume1/docker/family-hub
# With the image names as in compose.yaml: backend-go instead of backend if that is what it says
sudo docker tag ghcr.io/frankandreas/family-hub/backend:previous ghcr.io/frankandreas/family-hub/backend:latest
sudo docker tag ghcr.io/frankandreas/family-hub/frontend:previous ghcr.io/frankandreas/family-hub/frontend:latest
sudo docker stop hub-backend
# A copy of the database as it is now, in case the backup was the wrong one
sudo cp -p data/hub.db data/hub.db.before-restore
# The backup is unpacked next to the database and replaces it only if it is whole: after an
# error from gunzip the database is as it was; take an older backup then. Files that a killed
# container left beside the database go too: SQLite would apply them to the restored one.
sudo sh -c 'cp -p data/hub.db data/restored.db &&
    gunzip -c db-backups/hub-YYYYMMDD-HHMMSS.sqlite.gz > data/restored.db &&
    rm -f data/hub.db-journal data/hub.db-wal data/hub.db-shm &&
    mv data/restored.db data/hub.db'
sudo docker-compose up -d backend frontend
sudo docker-compose restart frontend
# Only there when the script's rollback failed or was cut off
sudo sh -c 'rm -f db-backups/UNDO-FAILED.txt db-backups/UPDATE-*.txt'
```

Check that the hub works and the family is there; later delete the copy (it holds the PIN hashes):
`sudo rm data/hub.db.before-restore`.

If only one of the two was updated last, the other one's `:previous` is older or missing: leave out its line
(`logs/update.log` says which images were kept). What was changed in the hub after the backup is lost.

Re-enable the task once a fixed version is published. After a failed switch from Python to Go, first put the Python
image's tag into `compose.yaml` ("Coming from the Python backend", "Back to Python"): the task would install the Go
backend again.

## The backend image is Go

`ghcr.io/frankandreas/family-hub/backend:latest` is the Go backend (`backend/`); no Python image is published any more.
Its former second name, `…/backend-go`, is no longer published: an installation whose `compose.yaml` still names it gets
no more updates (the script ends with "Up to date") until the `image` line says `…/backend:latest`.

### Coming from the Python backend

For an installation that still runs Python: `sudo docker ps --filter name=hub-backend` shows `uvicorn` under COMMAND,
not `hub serve`. Do this **before the next update**: disable the scheduled task, and enable it again at the end.

1. In `/volume1/docker/family-hub/compose.yaml`, swap the test under the backend's `healthcheck` for this one, which fits
   both backends. The image line stays:
   ```yaml
         test: [ "CMD-SHELL", "hub healthcheck 2>/dev/null || python3 -c 'import urllib.request; urllib.request.urlopen(\"http://localhost:8000/health\")' 2>/dev/null || exit 1" ]
   ```
   If the list under `environment` doesn't have it yet, add the soft memory cap:
   ```yaml
         - GOMEMLIMIT=64MiB
   ```
2. Copy the current `scripts/nas-update.sh` into the folder (`scripts/deploy-nas.sh` copies it too, but runs it as well:
   use it for step 4).
3. **Bring the database to the last Python version first.** The Go backend needs the database at schema version `0010`,
   which only the last Python image (`sha-3d12214`) makes; with any other version it doesn't start ("the database is at
   version …, this backend needs 0010") and the script puts Python back. If the hub wasn't updated since 2026-12-16, or
   you aren't sure, put the last Python image in the `image` line of the `backend` part, run the script once with
   `--force` (Python updates the database at its start), and put the name back that was there before (e.g. `:latest`):
   ```yaml
       image: ghcr.io/frankandreas/family-hub/backend:sha-3d12214
   ```
   ```bash
   sudo chmod +x /volume1/docker/family-hub/nas-update.sh
   sudo /volume1/docker/family-hub/nas-update.sh --force    # "Update complete, backend healthy"
   ```
   ```yaml
       image: ghcr.io/frankandreas/family-hub/backend:latest
   ```
4. Run the script. It backs up the database through the Python backend that is still running, then installs the Go one:
   ```bash
   sudo chmod +x /volume1/docker/family-hub/nas-update.sh
   sudo /volume1/docker/family-hub/nas-update.sh     # should end with "Update complete, backend healthy"
   ```
   If the Go backend doesn't get healthy within 5 minutes, the script puts Python and the database back by itself and
   ends with "rolled back to the previous version, which is healthy"; `logs/update.log` says why.
5. Check that the family can log in, at home and from outside, and that the apps and the wall work. **Everyone may have to
   log in again** after the switch; PINs stay as they are. Once you won't go back, the plain test from
   `docker-compose.yml` (`[ "CMD", "hub", "healthcheck" ]`) may replace the one from step 1.

What happens otherwise:

- **The healthcheck line is still Python's alone:** the Go backend is installed and works, but Docker counts the
  container as unhealthy, because there is no Python in it. The script asks the backend itself and goes on; every run
  logs "the healthcheck in compose.yaml doesn't fit it". Swap the line, then run `nas-update.sh --force`.
- **The script is older than the Go backend:** it makes its backup with the container's Python. This one update still
  works if the Python backend is running; every later one ends with "FAILED: database backup failed, not updating" and
  installs nothing. Copy the current script.

**Back to Python**, if you must: the last Python image is **`ghcr.io/frankandreas/family-hub/backend:sha-3d12214`**
(built from commit 3d12214). Put that tag in the `image` line of the `backend` part instead of `:latest`, with the test
line from step 1, and run the script. Python and Go share the database, so nothing is converted; restore a backup only if
"Rolling back an update by hand" says so. Stay on that tag only as long as you need to: it gets no more fixes. To come
forward to Go again, put `:latest` back in the `image` line
and run the script; until then the scheduled task keeps Python, as the tag never changes.
