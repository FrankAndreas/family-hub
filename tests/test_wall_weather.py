"""The wall's weather: Open-Meteo, asked by the backend with rounded coordinates, cached."""

import pytest

from helpers import login

from app import wall_weather

ANSWER = {
    "current": {"temperature_2m": 4.3, "weather_code": 2},
    "daily": {
        "time": ["2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"],
        "weather_code": [2, 3, 61, 71],
        "temperature_2m_max": [6.1, 7.0, 5.5, 1.2],
        "temperature_2m_min": [-1.0, 0.4, 2.0, -3.3],
        "precipitation_probability_max": [10, 20, 80, None],
    },
}


@pytest.fixture
def meteo(monkeypatch):
    """A fake Open-Meteo and a clock the test moves (seconds)."""
    state = {"calls": [], "fail": False, "now": 1000.0}

    def fetch(url, timeout=5):
        state["calls"].append(url)
        if state["fail"]:
            raise OSError("down")
        return ANSWER

    monkeypatch.setattr(wall_weather, "fetch_json", fetch)
    monkeypatch.setattr(wall_weather, "_now", lambda: state["now"])
    wall_weather.clear()
    yield state
    wall_weather.clear()


@pytest.fixture
def located(client):
    login(client)
    body = {**client.get("/api/wall/settings").json(), "latitude": 47.376887, "longitude": 8.541694}
    client.put("/api/wall/settings", json=body)


def test_weather_parsed(client, meteo, located):
    found = client.get("/api/wall/weather").json()
    assert found["current"] == {"temperature": 4.3, "code": 2}
    assert len(found["days"]) == 4
    assert found["days"][2] == {"date": "2026-12-04", "code": 61, "max": 5.5, "min": 2.0, "rain": 80}
    assert found["days"][3]["rain"] is None


def test_request_uses_rounded_coordinates(client, meteo, located):
    client.get("/api/wall/weather")
    assert "latitude=47.38&longitude=8.54" in meteo["calls"][0]
    assert meteo["calls"][0].startswith("https://api.open-meteo.com/v1/forecast?")


def test_cached_30_minutes(client, meteo, located):
    client.get("/api/wall/weather")
    meteo["now"] += 29 * 60
    client.get("/api/wall/weather")
    assert len(meteo["calls"]) == 1
    meteo["now"] += 2 * 60
    client.get("/api/wall/weather")
    assert len(meteo["calls"]) == 2


def test_last_good_kept_6_hours_on_error(client, meteo, located):
    client.get("/api/wall/weather")
    meteo["fail"] = True
    meteo["now"] += 5 * 3600
    assert client.get("/api/wall/weather").json()["current"]["temperature"] == 4.3


def test_none_after_6_hours(client, meteo, located):
    client.get("/api/wall/weather")
    meteo["fail"] = True
    meteo["now"] += 6 * 3600 + 60
    assert client.get("/api/wall/weather").status_code == 404


def test_error_at_first_404(client, meteo, located):
    meteo["fail"] = True
    assert client.get("/api/wall/weather").status_code == 404


def test_no_location_404(client, meteo):
    assert client.get("/api/wall/weather").status_code == 404
    assert meteo["calls"] == []
