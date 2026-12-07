# Family chat: Open WebUI behind the hub login

## Why

The family wants an LLM chat like the ones Andreas already builds into his apps, on the **Infomaniak AI API** (an
OpenAI-compatible API, the key he already has). Each person should keep their own chat history, so the chat must know
who is using it. The hub is already the family's login: the chat should be **a tile on the hub, and opening it should
not ask for a second login**, at home or from outside.

Writing a chat ourselves isn't worth it (streaming, markdown and code rendering, history, uploads, model choice):
**Open WebUI** does all of that and can take the logged-in user from a request header ("trusted header" login). What
is missing is something that checks the hub login before a request reaches Open WebUI and sets that header.

## Approaches

1. **A gate container (Caddy) in front of Open WebUI, asking a new hub endpoint on every request. — Chosen.**
   The Synology's reverse proxy (Login Portal → Reverse Proxy) can only forward; it can't ask another service first.
   And from outside, the Cloudflare tunnel goes straight to `<NAS_IP>:<port>`, past the Synology's proxy. So the check
   has to sit on the port itself: a stock Caddy container with `forward_auth`. The hub only needs one small endpoint
   that reuses the login rules the apps already use.
2. **The hub as an OIDC provider**, which Open WebUI supports natively. One click ("Log in with Family Hub") instead
   of none, and a large, security-sensitive addition to the hub (authorization code flow, clients, consent). Only
   worth it if more third-party apps come. Not chosen.
3. **Hand-written `auth_request` in the Synology's own nginx config.** DSM updates overwrite it. Not chosen.

## Goals

- Opening the chat (from its tile, or a bookmark) at home or from outside lands the person in **their own** Open
  WebUI account, without a login of its own.
- Who may use the chat is the hub's tile access (Einstellungen → Apps, app key `chat`), like every other app. Someone
  without access gets a plain "no access" page.
- Ending a hub login (log out everywhere, a new PIN, a deactivated person) also ends access to the chat at once.
- The endpoint is general: any later third-party app with trusted-header login can sit behind the same gate with its
  own app key.

## Non-goals

- Hub data in the chat (calendar, lists as tools or MCP): maybe later, separately.
- Mapping hub roles to Open WebUI roles or groups. The Open WebUI admin manages roles and which models each user may
  use, in Open WebUI.
- Spending limits per person (Open WebUI has none; usage is watched in the Infomaniak console).
- Open WebUI's own password logins.
- Web search (off for now; could be turned on later in Open WebUI's settings).
- Private chats from the admin: the admin can read everyone's chats (Open WebUI's default, kept on purpose).

## Anti-goals (a failure even if it works)

- Open WebUI reachable without going through the gate (its port published, or reachable on the LAN): anyone could
  send the user header themselves and be anyone.
- A client-supplied `X-Hub-*` header ever reaching Open WebUI.
- A hub cookie or Cloudflare token in a log.
- A home address leaking to outside (as everywhere in the hub).

## Design

```
 browser ──► DSM reverse proxy (chat.local.<domain>, HTTPS) ─┐
 browser ──► Cloudflare tunnel (chat.<domain>) ──────────────┤
                                                             ▼
                                          gate (Caddy) :GATE_PORT
                          forward_auth ──► hub  GET /api/apps/chat/forward-auth
                                    200 + X-Hub-User / X-Hub-Name
                                                             ▼
                                          open-webui :8080 (internal network only)
                                                             ▼
                                          Infomaniak AI API (OpenAI-compatible)
```

### 1. Hub: `GET /api/apps/{key}/forward-auth`

Caddy's `forward_auth` sends a copy of every request (always as GET, with the original's headers including the cookie,
`Cf-Connecting-Ip` and `Cf-Access-Jwt-Assertion`, plus `X-Forwarded-Method`, `-Proto`, `-Host`, `-Uri`) to this
endpoint. The endpoint answers:

- **200**, the person may use the app. Response headers:
  - `X-Hub-User: person-<id>@<COOKIE_DOMAIN>` (e.g. `person-3@local.example.ch`). The person's **id**, not their e-mail
    address: children often have none, an address can change, and the chat history must stay with the person. Open
    WebUI only uses it as an account name.
  - `X-Hub-Name: <name>`: Open WebUI takes it as the display name when it creates the account.
- **No login:**
  - At home, for a page load (GET with `Accept: text/html`): **302** to `<HUB_PUBLIC_URL>/?next=<the original
    address>`. The hub's login already sends people back to an app's address on its start page. Scheme and host of
    that address come from the tile's own home address, the path from `X-Forwarded-Uri`: the hub's nginx overwrites
    `X-Forwarded-Proto` with `http`, and an `http://` address isn't one of the start page's (builder check;
    *my call*).
  - Otherwise (from outside, a fetch, a websocket, or `HUB_PUBLIC_URL` not set): **401** with a short plain text.
    From outside, Cloudflare Access asks for its e-mail code itself; a 401 there means a person unknown by e-mail, a
    wrong audience or Cloudflare's keys out of reach (as for the other apps).
- **403** with a short "no access" text when the person isn't ticked on the tile; **404** for an unknown key.

Caddy passes every non-2xx answer (status, headers, body) straight to the browser, so these answers are what the person
sees.

**Who is asking** follows `session_api._login` (home vs. outside by `Cf-Connecting-Ip`; from outside only the
Cloudflare token, checked against the tile's `cf_audience` if it has one; at home only the `hub_session` cookie),
**with one difference: the `Authorization` header is ignored.** Open WebUI's own front-end sends its own token as
`Authorization: Bearer …` on its API calls; read as a hub token it would fail and lock everyone out.

**Renewal.** A hub login runs out after 30 days without opening the hub. Someone who only opens the chat directly would
lose it, so in a login's last week (`renew`, as `/api/session`) a page load is sent through the hub once:
302 to `<HUB_PUBLIC_URL>/?next=<the original address>`, which renews and sends them straight back. To avoid a loop
when renewal doesn't take, the 302 sets a cookie on the chat's host (`hub_renew_tried`, a day, `HttpOnly`, `Secure`)
and no renewal redirect happens while it is there.

The endpoint counts as use of the app (`session_api.note_use`, at most a write per hour). Nothing is cached: every
request asks the hub, so a revoked login stops at once. The load is a JWT check and a few indexed lookups per request.

Header values must be latin-1 for HTTP: a name with characters outside it (e.g. emoji) is sent without them, or the
`X-Hub-Name` header is left out (Open WebUI then shows the account name). Builder's call which.

### 2. The gate and Open WebUI (`deploy/chat/` in this repository)

A `compose.yaml`, a `Caddyfile`, and an `.env.example`, set up on the NAS in their own folder
(`/volume1/docker/family-chat`), like the hub itself.

- **gate**: the official `caddy` image (pinned), plain HTTP (TLS ends at the DSM proxy or Cloudflare), the only
  published port (`GATE_PORT`, e.g. 8087). In this order:
  1. remove any `X-Hub-User` / `X-Hub-Name` from the incoming request;
  2. `forward_auth` to the hub (`HUB_INTERNAL_URL`, e.g. `http://<NAS_IP>:8086`, the hub's frontend, which passes
     `/api/` on to the backend with all headers), `uri /api/apps/chat/forward-auth`, `copy_headers X-Hub-User
     X-Hub-Name`;
  3. `reverse_proxy open-webui:8080` (Caddy handles websockets and streamed answers by itself).

  Open WebUI's static files (its built JS/CSS, icons, manifest) skip the check: they hold no data and are most of a
  page load's requests. The exact paths are to be checked against the pinned Open WebUI version; when unsure, check.
- **open-webui**: a pinned version tag (not `main`), **no published port**, on an internal network shared only with
  the gate, data in a named volume. Settings:
  - `OPENAI_API_BASE_URL` (the Infomaniak OpenAI-compatible base URL, as in the other apps) and `OPENAI_API_KEY`
    from `.env`; `ENABLE_OLLAMA_API=false`;
  - `WEBUI_AUTH_TRUSTED_EMAIL_HEADER=X-Hub-User`, `WEBUI_AUTH_TRUSTED_NAME_HEADER=X-Hub-Name`;
  - new accounts are active users right away (`DEFAULT_USER_ROLE=user`, not `pending`), no login form, no sign-up
    from outside the trusted header;
  - signing out leads to the hub's `/logout?next=<chat address>` (if the pinned version supports a sign-out
    redirect);
  - `WEBUI_URL` set to the home address.

  **Features (decided by Andreas):** everything model-related goes through the **Infomaniak AI API**, nothing runs a
  model on the NAS:
  - chat;
  - **document uploads**: embeddings through Infomaniak (Open WebUI's OpenAI-compatible embedding engine), so no local
    embedding model is downloaded or run;
  - **image generation** through Infomaniak's image models;
  - **speech to text** (audio file to text) through Infomaniak's transcription models;
  - **text to speech** only if Infomaniak offers it; otherwise off (*my call*: not the browser's built-in voice,
    to keep "through Infomaniak" true);
  - **web search off**.

  Also off (*my calls*, nothing leaves the house except to Infomaniak and the hub): users adding their own API
  connections ("direct connections"), community sharing, and Open WebUI's update check and model downloads
  (offline mode, if the pinned version's offline mode doesn't also block the Infomaniak calls).

  Which Infomaniak models exist for embeddings, images, transcription and speech, and their exact names: to be looked
  up in Infomaniak's API docs when building; set as defaults in `.env.example`.

  **The NAS is a DS720+** (Celeron J4125, little RAM). So: the smallest Open WebUI image the pinned version offers
  (a "slim" variant without bundled models, if there is one), a memory limit on both containers in the compose file
  (*my call*: about 1 GB for Open WebUI, 64 MB for Caddy; adjust after watching it run), and nothing that runs a
  model locally.

  **Admins see all chats (decided by Andreas):** Open WebUI's default stays: its admin can open and export every
  user's chats. The README section says so, so the family knows.

  **A shared device must switch accounts with the hub login.** After the first sign-in Open WebUI knows the user by
  its own token, kept in the browser. When A logs out of the hub and B logs in on the same iPad, B must not see A's
  chats. The pinned version must reject a token whose user doesn't match `X-Hub-User` (recent versions answer "user
  mismatch" and sign in again from the header). This **decides the version choice** and is on the manual check list.
  If no usable version does it, the gate must do it instead, for example by also setting a cookie on the chat host
  that holds the hub person and clearing Open WebUI's token when that person changes (*my call*; tell Andreas
  before building that fallback).

  The exact variable names and how they combine (does trusted-header login still create accounts with sign-up
  turned off? which variable hides the login form?) must be **checked against the pinned version** and the result
  written into the compose file's comments.
- Log rotation as in the hub's compose file.

### 3. Set-up (a new section in `README_DOCKER.md`, "The family chat")

1. In the hub: Einstellungen → Apps → a tile "Chat": home address `https://chat.local.<domain>`, outside address
   `https://chat.<domain>`, app key `chat`, **at first only the admin parent ticked**.
2. On the NAS: the folder, `.env` (Infomaniak key and base URL, `GATE_PORT`, `HUB_INTERNAL_URL`), `docker compose up
   -d`. `HUB_PUBLIC_URL` must be set in the hub's `.env` for the login redirect.
3. DSM: Login Portal → Advanced → Reverse Proxy → Create: `chat.local.<domain>` HTTPS 443 → HTTP `localhost`
   `GATE_PORT`; **Custom Header → Create → WebSocket**; a longer proxy read timeout for long answers if the default
   cuts them off; the `*.local.<domain>` certificate.
4. Cloudflare: tunnel route `chat` → `HTTP <NAS_IP>:GATE_PORT`; add `chat.<domain>` to the family Access application
   (or its own, with its AUD tag on the tile).
5. **Open the chat yourself first**: Open WebUI makes its first account the admin. Then tick the others on the tile and
   set in Open WebUI which models users may pick.

## Testing

- Hub endpoint, in the style of `tests/test_apps.py`: 200 with the right headers (home cookie; outside Cloudflare
  token); `Authorization: Bearer <garbage>` beside a valid cookie still 200; a hub token as Bearer alone at home is
  not a login; a hub cookie from outside is not a login; 302 vs. 401 for no login (page load at home / fetch /
  outside / no `HUB_PUBLIC_URL`); the `next` address built from `X-Forwarded-*`; 403 without access; 404 unknown key;
  an ended login (log out everywhere, new PIN, deactivated) → not logged in; renewal 302 once, not again with the
  marker cookie; a name outside latin-1.
- The gate: a manual check list in the README section, run once on the NAS: a spoofed `X-Hub-User` sent from a
  browser is ignored; Open WebUI's port is not reachable from the LAN; a person without access gets the 403;
  streaming answers and the websocket work through the DSM proxy and through Cloudflare; logging out in the hub ends
  the chat session on the next request; on one browser, person A logs out of the hub, person B logs in, and the chat
  shows B's account and none of A's chats; a document upload, an image, and an audio transcription each work through
  Infomaniak; the containers stay within their memory limits.

## Left to the builder

- Caddyfile details, the static-file paths that skip the check, and how the gate reaches the hub.
- Whether the renewal marker and the latin-1 handling look exactly as described, as long as they behave so.
- The wording of the 401/403 texts (German and English by `Accept-Language` or the hub's default language).
