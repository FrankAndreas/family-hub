"""The gate in front of an app that has no hub login of its own (Caddy forward_auth): who is asking, and may they.

Caddy asks on every request; the answer's headers say who it is (X-Hub-User, X-Hub-Name), which the app trusts because
only the gate can reach it."""

from fastapi import APIRouter, Depends, Request
from fastapi.responses import PlainTextResponse
from sqlalchemy.orm import Session

from . import auth, cloudflare, config, models, session_api
from .database import get_db

router = APIRouter(tags=["apps"])
TEXTS = {
    "de": {"login": "Nicht angemeldet.", "access": "Kein Zugriff auf diese App.", "app": "Unbekannte App."},
    "en": {"login": "Not logged in.", "access": "No access to this app.", "app": "Unknown app."},
}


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
    """The name as an HTTP header can carry it (latin-1); None if nothing is left."""
    return name.encode("latin-1", "ignore").decode("latin-1").strip() or None


@router.get("/api/apps/{key}/forward-auth")
def forward_auth(key: str, request: Request, db: Session = Depends(get_db)):
    texts = TEXTS[config.default_language()]
    tile = models.Tile.by_key(db, key)
    if tile is None:
        return PlainTextResponse(texts["app"], status_code=404)
    person = _person(request, db, tile)
    if person is None:
        return PlainTextResponse(texts["login"], status_code=401)
    if person not in tile.people:
        return PlainTextResponse(texts["access"], status_code=403)
    session_api.note_use(db, session_api.AppLogin(person, tile))
    db.commit()
    headers = {"X-Hub-User": hub_user(person)}
    name = header_name(person.name)
    if name is not None:
        headers["X-Hub-Name"] = name
    return PlainTextResponse("", headers=headers)
