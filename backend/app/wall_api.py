"""The wall (spec 2026-12-02 wall view): what the screen on the wall reads, without a login, at home only. Its
settings are the parents'."""

from fastapi import APIRouter, Depends, Request, status

from . import auth, config
from .errors import api_error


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


@router.get("/ping", dependencies=public)
def ping():
    return {"ok": True}
