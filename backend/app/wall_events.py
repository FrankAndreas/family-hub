"""The wall's calendar (spec 2026-12-02 wall view): today's and tomorrow's events from the planner (its no-login,
home-only /api/events and /api/calendars), trimmed to what the wall shows. Fresh for 10 minutes; when the planner
can't be reached, the last good answer while it is for the same days."""

import json
import logging
import threading
import time
import urllib.error
import urllib.request
from datetime import date, datetime, time as clock, timedelta

from . import config

logger = logging.getLogger(__name__)

FRESH = 10 * 60

_lock = threading.Lock()
# (planner, today) -> (fetched at, answer)
_cache: dict[tuple[str, date], tuple[float, dict]] = {}


def _now() -> float:
    return time.monotonic()


def _today() -> date:
    # The container's TZ (Europe/Zurich), as the planner's days
    return datetime.now().date()


def fetch_json(url: str, timeout: float = 5) -> object:
    try:
        with urllib.request.urlopen(url, timeout=timeout) as response:
            return json.loads(response.read())
    except urllib.error.HTTPError as error:
        if error.code == 400:
            logger.warning("The planner refused the hub (400): add the address in PLANNER_URL to its ALLOWED_HOSTS")
        raise


def clear() -> None:
    with _lock:
        _cache.clear()


def _span(entry: dict) -> tuple[datetime, datetime]:
    """Start and end as local times without zone; a date is its midnight."""
    if entry["all_day"]:
        return (
            datetime.combine(date.fromisoformat(entry["start"]), clock()),
            datetime.combine(date.fromisoformat(entry["end"]), clock()),
        )
    start, end = (datetime.fromisoformat(entry[k]) for k in ("start", "end"))
    return start.astimezone().replace(tzinfo=None), end.astimezone().replace(tzinfo=None)


def _shape(raw_events: list[dict], calendars: list[dict], today: date) -> dict:
    colors = {c["id"]: c["color"] for c in calendars}
    timed = []
    for entry in raw_events:
        start, end = _span(entry)
        end = max(end, start + timedelta(minutes=1))  # an event without length still shows on its day
        timed.append((entry, start, end))
    timed.sort(key=lambda item: (not item[0]["all_day"], item[1], item[0]["title"]))
    days = []
    for offset in (0, 1):
        day = today + timedelta(days=offset)
        begin, finish = datetime.combine(day, clock()), datetime.combine(day + timedelta(days=1), clock())
        events = [
            {
                "title": entry["title"],
                "start": entry["start"],
                "end": entry["end"],
                "all_day": entry["all_day"],
                # One dot per colour: a person's two calendars share the person's colour
                "colors": list(dict.fromkeys(colors[i] for i in entry["calendar_ids"] if i in colors)),
            }
            for entry, start, end in timed
            if start < finish and end > begin
        ]
        days.append({"date": day.isoformat(), "events": events})
    return {"days": days}


def events() -> dict | None:
    planner = config.settings().planner_url
    if not planner:
        return None
    today, now = _today(), _now()
    key = (planner, today)
    with _lock:
        cached = _cache.get(key)
    if cached and now - cached[0] < FRESH:
        return cached[1]
    span = f"from={today.isoformat()}&to={(today + timedelta(days=2)).isoformat()}"
    try:
        raw = fetch_json(f"{planner}/api/events?{span}")
        calendars = fetch_json(f"{planner}/api/calendars")
        found = _shape(raw, calendars, today)  # type: ignore[arg-type]
    except Exception as error:  # the planner restarting, or answering something else: the last good answer
        logger.warning("Events from the planner failed (%s)", type(error).__name__)
        return cached[1] if cached else None
    with _lock:
        # Only today's answer is worth keeping
        _cache.clear()
        _cache[key] = (now, found)
    return found
