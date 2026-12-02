"""The wall's calendar: today's and tomorrow's events from the planner, trimmed to what the wall shows, cached."""

from datetime import date, datetime, timedelta

import pytest

from app import wall_events

TODAY = date(2026, 12, 2)
PLANNER = "http://192.168.1.5:8090"


def at(day: date, hour: int, minute: int = 0) -> str:
    """A time on that day in the hub's (local) zone, as the planner writes it: with its offset."""
    return datetime(day.year, day.month, day.day, hour, minute).astimezone().isoformat()


def event(title, start, end, all_day=False, calendar_ids=(1,)):
    return {
        "key": f"{title}|{start}",
        "uid": title,
        "title": title,
        "start": start,
        "end": end,
        "all_day": all_day,
        "location": "Hallenbad",
        "description": "secret notes",
        "calendar_ids": list(calendar_ids),
    }


CALENDARS = [{"id": 1, "color": "#ff0000"}, {"id": 2, "color": "#00ff00"}]


@pytest.fixture
def planner(monkeypatch, configure):
    """A fake planner (its /api/events and /api/calendars) and a clock the test moves (seconds)."""
    configure(PLANNER_URL=PLANNER)
    state = {"calls": [], "fail": False, "now": 1000.0, "events": []}

    def fetch(url, timeout=5):
        state["calls"].append(url)
        if state["fail"]:
            raise OSError("down")
        return CALENDARS if url.endswith("/api/calendars") else state["events"]

    monkeypatch.setattr(wall_events, "fetch_json", fetch)
    monkeypatch.setattr(wall_events, "_now", lambda: state["now"])
    monkeypatch.setattr(wall_events, "_today", lambda: TODAY)
    wall_events.clear()
    yield state
    wall_events.clear()


def days(client) -> list[dict]:
    return client.get("/api/wall/events").json()["days"]


def test_asks_for_today_and_tomorrow(client, planner):
    client.get("/api/wall/events")
    assert f"{PLANNER}/api/events?from=2026-12-02&to=2026-12-04" in planner["calls"]


def test_trimmed_fields(client, planner):
    planner["events"] = [event("Schwimmen", at(TODAY, 7, 30), at(TODAY, 8, 30))]
    found = days(client)
    assert [d["date"] for d in found] == ["2026-12-02", "2026-12-03"]
    assert found[0]["events"] == [
        {
            "title": "Schwimmen",
            "start": at(TODAY, 7, 30),
            "end": at(TODAY, 8, 30),
            "all_day": False,
            "colors": ["#ff0000"],
        }
    ]
    assert found[1]["events"] == []


def test_colors_from_calendars(client, planner):
    planner["events"] = [event("Elternabend", at(TODAY, 18), at(TODAY, 19), calendar_ids=(2, 1))]
    assert days(client)[0]["events"][0]["colors"] == ["#00ff00", "#ff0000"]


def test_multi_day_event_on_both_days(client, planner):
    """On every day it overlaps (an all-day end is exclusive, as is a time end at midnight); all-day first, then by
    start."""
    tomorrow = TODAY + timedelta(days=1)
    planner["events"] = [
        event("Ausflug", "2026-12-02", "2026-12-04", all_day=True),
        event("Nachtschicht", at(TODAY, 23), at(tomorrow, 1)),
        event("Bis Mitternacht", at(TODAY, 22), at(tomorrow, 0)),
        event("Morgen", "2026-12-03", "2026-12-04", all_day=True),
    ]
    today, next_day = days(client)
    assert [e["title"] for e in today["events"]] == ["Ausflug", "Bis Mitternacht", "Nachtschicht"]
    assert [e["title"] for e in next_day["events"]] == ["Ausflug", "Morgen", "Nachtschicht"]


def test_cached_10_minutes(client, planner):
    client.get("/api/wall/events")
    planner["now"] += 9 * 60
    client.get("/api/wall/events")
    assert len(planner["calls"]) == 2
    planner["now"] += 2 * 60
    client.get("/api/wall/events")
    assert len(planner["calls"]) == 4


def test_outage_keeps_last_good_same_day(client, planner):
    planner["events"] = [event("Schwimmen", at(TODAY, 7), at(TODAY, 8))]
    client.get("/api/wall/events")
    planner["fail"] = True
    planner["now"] += 60 * 60
    assert days(client)[0]["events"][0]["title"] == "Schwimmen"


def test_outage_new_day_404(client, planner, monkeypatch):
    client.get("/api/wall/events")
    planner["fail"] = True
    monkeypatch.setattr(wall_events, "_today", lambda: TODAY + timedelta(days=1))
    assert client.get("/api/wall/events").status_code == 404


def test_no_planner_404(client, configure):
    configure(PLANNER_URL=None)
    assert client.get("/api/wall/events").status_code == 404


def test_one_dot_per_colour(client, planner, monkeypatch):
    """One person's two calendars (Google and iCloud) carry the person's one colour: one dot, not two."""
    monkeypatch.setattr(
        wall_events,
        "fetch_json",
        lambda url, timeout=5: (
            [{"id": 1, "color": "#ff0000"}, {"id": 2, "color": "#ff0000"}, {"id": 3, "color": "#00ff00"}]
            if url.endswith("/api/calendars")
            else [event("Fest", at(TODAY, 18), at(TODAY, 19), calendar_ids=(1, 2, 3))]
        ),
    )
    assert days(client)[0]["events"][0]["colors"] == ["#ff0000", "#00ff00"]


def test_cache_keeps_only_today(client, planner, monkeypatch):
    client.get("/api/wall/events")
    monkeypatch.setattr(wall_events, "_today", lambda: TODAY + timedelta(days=1))
    client.get("/api/wall/events")
    assert [key[1] for key in wall_events._cache] == [TODAY + timedelta(days=1)]
