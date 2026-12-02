"""The wall's weather (spec 2026-12-02 wall view): Open-Meteo (no key), asked by the backend only, with the rounded
coordinates from the wall settings. Fresh for 30 minutes; when Open-Meteo fails, the last good answer for 6 hours."""

import json
import logging
import threading
import time
import urllib.parse
import urllib.request

logger = logging.getLogger(__name__)

URL = "https://api.open-meteo.com/v1/forecast"
FRESH = 30 * 60
KEEP = 6 * 3600

_lock = threading.Lock()
# (lat, lon) -> (fetched at, answer)
_cache: dict[tuple[float, float], tuple[float, dict]] = {}


def _now() -> float:
    return time.monotonic()


def fetch_json(url: str, timeout: float = 5) -> dict:
    request = urllib.request.Request(url, headers={"User-Agent": "family-hub"})
    with urllib.request.urlopen(request, timeout=timeout) as response:
        found: dict = json.loads(response.read())
        return found


def clear() -> None:
    with _lock:
        _cache.clear()


def _url(lat: float, lon: float) -> str:
    query = urllib.parse.urlencode(
        {
            "latitude": f"{lat:.2f}",
            "longitude": f"{lon:.2f}",
            "current": "temperature_2m,weather_code",
            "daily": "weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max",
            "forecast_days": 4,
            "timezone": "auto",
        },
        safe=",",
    )
    return f"{URL}?{query}"


def _parse(raw: dict) -> dict:
    current, daily = raw["current"], raw["daily"]
    days = [
        {
            "date": daily["time"][i],
            "code": daily["weather_code"][i],
            "max": daily["temperature_2m_max"][i],
            "min": daily["temperature_2m_min"][i],
            "rain": daily["precipitation_probability_max"][i],
        }
        for i in range(len(daily["time"]))
    ]
    return {"current": {"temperature": current["temperature_2m"], "code": current["weather_code"]}, "days": days}


def weather(lat: float, lon: float) -> dict | None:
    key = (round(lat, 2), round(lon, 2))
    now = _now()
    with _lock:
        cached = _cache.get(key)
    if cached and now - cached[0] < FRESH:
        return cached[1]
    try:
        found = _parse(fetch_json(_url(*key)))
    except Exception as error:  # Open-Meteo down, slow or changed: the last good answer for a while
        logger.warning("Weather from Open-Meteo failed (%s)", type(error).__name__)
        return cached[1] if cached and now - cached[0] < KEEP else None
    with _lock:
        _cache[key] = (now, found)
    return found
