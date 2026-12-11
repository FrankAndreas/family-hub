"""The gate in front of an app that has no hub login of its own (Caddy forward_auth): who is asking, and may they.

Caddy asks on every request; the answer's headers say who it is (X-Hub-User, X-Hub-Name) and their theme (X-Hub-Theme),
which the app trusts because only the gate can reach it."""

from urllib.parse import quote, urlsplit

from fastapi import APIRouter, Depends, Request
from fastapi.responses import PlainTextResponse, RedirectResponse
from sqlalchemy.orm import Session

from . import auth, cloudflare, config, models, session_api
from .database import get_db

router = APIRouter(tags=["apps"])
TEXTS = {
    "de": {"login": "Nicht angemeldet.", "access": "Kein Zugriff auf diese App.", "app": "Unbekannte App."},
    "en": {"login": "Not logged in.", "access": "No access to this app.", "app": "Unknown app."},
}
# Set when a page load was sent through the hub to renew the login, so a renewal that doesn't take (say, a browser that
# drops the cookie) costs one detour a day rather than a loop
RENEW_MARKER = "hub_renew_tried"
RENEW_MARKER_AGE = 86400


def _person(request: Request, db: Session, tile: models.Tile) -> models.Person | None:
    # No HTTPBearer, unlike session_api._login: the app behind the gate sends its own Authorization header, which must
    # never count as a hub login
    if auth.through_tunnel(request):
        return cloudflare.person_for(request, db, tile.cf_audience)
    return auth.person_for_token(db, request.cookies.get(auth.COOKIE))


def hub_user(person: models.Person) -> str:
    """A stable address for the app's own accounts: the id never changes, a name or e-mail address may."""
    return f"person-{person.id}@{config.settings().cookie_domain or 'hub.local'}"


def header_name(name: str) -> str | None:
    """The name as an HTTP header can carry it (latin-1, no control characters); None if nothing is left."""
    text = name.encode("latin-1", "ignore").decode("latin-1")
    return "".join(c for c in text if c >= " " and c != "\x7f").strip() or None


def _page_load(request: Request) -> bool:
    """A browser opening a page, the one request that can follow a redirect to the hub and come back."""
    method = request.headers.get("X-Forwarded-Method", request.method)
    return method == "GET" and "text/html" in request.headers.get("Accept", "") and "Upgrade" not in request.headers


def back_to(tile: models.Tile, forwarded_uri: str | None) -> str:
    """The page to return to after the hub: on the app's own address (the hub only sends people back to the family's
    domain, and the forwarded URI comes from the browser), so only its path is taken from the request."""
    base = urlsplit(tile.local_url)
    path = (
        forwarded_uri if forwarded_uri and forwarded_uri.startswith("/") and not forwarded_uri.startswith("//") else "/"
    )
    return f"{base.scheme}://{base.netloc}{path}"


def _via_hub(tile: models.Tile, request: Request) -> RedirectResponse:
    target = back_to(tile, request.headers.get("X-Forwarded-Uri"))
    return RedirectResponse(f"{config.settings().hub_public_url}/?next={quote(target, safe='')}", status_code=302)


@router.get("/api/apps/{key}/forward-auth")
def forward_auth(key: str, request: Request, db: Session = Depends(get_db)):
    texts = TEXTS[config.default_language()]
    tile = models.Tile.by_key(db, key)
    if tile is None:
        return PlainTextResponse(texts["app"], status_code=404)
    person = _person(request, db, tile)
    if person is None:
        # From outside Cloudflare Access does the login, and the hub can't help
        if not auth.through_tunnel(request) and config.settings().hub_public_url and _page_load(request):
            return _via_hub(tile, request)
        return PlainTextResponse(texts["login"], status_code=401)
    if person not in tile.people:
        return PlainTextResponse(texts["access"], status_code=403)
    session_api.note_use(db, session_api.AppLogin(person, tile))
    db.commit()
    # The person's theme, for an app that shows the family look without a login of its own (Brick Tidy)
    headers = {"X-Hub-User": hub_user(person), "X-Hub-Theme": person.theme_or_default}
    name = header_name(person.name)
    if name is not None:
        headers["X-Hub-Name"] = name
    token = request.cookies.get(auth.COOKIE)
    if (
        not auth.through_tunnel(request)
        and config.settings().hub_public_url
        and token
        and session_api._ends_soon(token)
        and RENEW_MARKER not in request.cookies
        and _page_load(request)
    ):
        # The hub renews a login that comes to it (auth.renew) and sends the browser straight back
        response = _via_hub(tile, request)
        response.set_cookie(
            RENEW_MARKER,
            "1",
            max_age=RENEW_MARKER_AGE,
            secure=config.settings().cookie_secure,
            httponly=True,
            samesite="lax",
        )
        return response
    return PlainTextResponse("", headers=headers)
