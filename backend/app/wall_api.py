"""The wall (spec 2026-12-02 wall view): what the screen on the wall reads, without a login, at home only. Its
settings are the parents'."""

from fastapi import APIRouter, Depends, Request, status
from fastapi.responses import FileResponse
from sqlalchemy.orm import Session

from . import auth, config, models, schemas, wall_events, wall_photos, wall_weather
from .database import get_db
from .errors import api_error

SETTINGS_ID = 1
DEFAULTS = dict(
    calendar_seconds=30,
    clock_seconds=15,
    photo_seconds=8,
    photos_per_round=4,
    hold_minutes=3,
    night_from="22:00",
    night_to="06:30",
    night_style="dim",
)


def wall_guard(request: Request) -> None:
    """Home only, and only under the hub's own names (WALL_HOSTS): these answers need no login, so a web page opened
    at home that points a name of its own at the NAS (DNS rebinding) must get nothing."""
    auth.require_home(request)
    hosts = config.settings().wall_hosts
    host = request.headers.get("host", "").rsplit(":", 1)[0].strip("[]").lower()
    if hosts and host not in hosts:
        raise api_error(status.HTTP_400_BAD_REQUEST, "bad_host")


router = APIRouter(prefix="/api/wall", tags=["wall"])
public = [Depends(wall_guard)]


def current_settings(db: Session) -> models.WallSettings:
    """The one row; until a parent saved, the defaults (not stored: the wall's reads never write)."""
    found = db.get(models.WallSettings, SETTINGS_ID)
    return found if found is not None else models.WallSettings(id=SETTINGS_ID, **DEFAULTS)


def _settings_out(found: models.WallSettings) -> schemas.WallSettingsOut:
    return schemas.WallSettingsOut(
        latitude=found.latitude,
        longitude=found.longitude,
        calendar_seconds=found.calendar_seconds,
        clock_seconds=found.clock_seconds,
        photo_seconds=found.photo_seconds,
        photos_per_round=found.photos_per_round,
        hold_minutes=found.hold_minutes,
        night_from=found.night_from,
        night_to=found.night_to,
        night_style=found.night_style,  # type: ignore[arg-type]
        theme=found.theme or config.DEFAULT_THEME,  # type: ignore[arg-type]
    )


@router.get("/settings", response_model=schemas.WallSettingsOut, dependencies=[Depends(auth.require_parent)])
def get_settings(db: Session = Depends(get_db)):
    return _settings_out(current_settings(db))


@router.put("/settings", response_model=schemas.WallSettingsOut, dependencies=[Depends(auth.require_parent)])
def put_settings(body: schemas.WallSettingsIn, db: Session = Depends(get_db)):
    found = current_settings(db)
    db.add(found)
    for name, value in body.model_dump().items():
        setattr(found, name, value)
    # Only rounded coordinates (~1 km) are kept, and so only they leave the NAS
    found.latitude = None if body.latitude is None else round(body.latitude, 2)
    found.longitude = None if body.longitude is None else round(body.longitude, 2)
    db.commit()
    return _settings_out(found)


@router.get("/config", response_model=schemas.WallConfigOut, dependencies=public)
def wall_config(db: Session = Depends(get_db)):
    found = _settings_out(current_settings(db))
    settings = config.settings()
    return schemas.WallConfigOut(
        **found.model_dump(exclude={"latitude", "longitude"}),
        language=settings.default_language,
        screens=schemas.WallScreens(
            calendar=bool(settings.planner_url),
            weather=found.latitude is not None,
            photos=settings.photo_dir is not None,
        ),
    )


@router.get("/weather", dependencies=public)
def wall_weather_now(db: Session = Depends(get_db)):
    found = current_settings(db)
    answer = None
    if found.latitude is not None and found.longitude is not None:
        answer = wall_weather.weather(found.latitude, found.longitude)
    if answer is None:
        raise api_error(status.HTTP_404_NOT_FOUND, "no_weather")
    return answer


@router.get("/events", dependencies=public)
def wall_events_now():
    answer = wall_events.events()
    if answer is None:
        raise api_error(status.HTTP_404_NOT_FOUND, "no_events")
    return answer


@router.get("/photos", dependencies=public)
def wall_photo_list():
    ids = wall_photos.photo_ids()
    if ids is None:
        raise api_error(status.HTTP_404_NOT_FOUND, "no_photos")
    return {"ids": ids}


@router.get("/photos/{photo}", dependencies=public)
def wall_photo(photo: str):
    path = wall_photos.scaled(photo)
    if path is None:
        raise api_error(status.HTTP_404_NOT_FOUND, "photo_not_found")
    return FileResponse(path, media_type="image/jpeg", headers={"Cache-Control": "public, max-age=86400"})
