"""The wall's settings: parents change them at home; the wall reads what it needs (without the coordinates)."""

from helpers import THROUGH_TUNNEL, login, make_person


def settings(client) -> dict:
    return client.get("/api/wall/settings").json()


def test_defaults_without_a_row(client):
    c = client.get("/api/wall/config").json()
    assert (
        c["calendar_seconds"],
        c["clock_seconds"],
        c["photo_seconds"],
        c["photos_per_round"],
        c["hold_minutes"],
    ) == (
        30,
        15,
        8,
        4,
        3,
    )
    assert (c["night_from"], c["night_to"], c["night_style"]) == ("22:00", "06:30", "dim")
    assert c["theme"] == "aurora"
    assert c["screens"] == {"calendar": False, "weather": False, "photos": False}
    assert c["language"] == "de"
    assert "latitude" not in c and "longitude" not in c


def test_screens_follow_configuration(client, configure, tmp_path):
    configure(PLANNER_URL="http://192.168.1.5:8090", PHOTO_DIR=str(tmp_path))
    assert client.get("/api/wall/config").json()["screens"] == {"calendar": True, "weather": False, "photos": True}


def test_config_refused_through_tunnel(client):
    assert client.get("/api/wall/config", headers=THROUGH_TUNNEL).status_code == 403


def test_parent_saves_rounded_coordinates(client):
    login(client)
    body = {**settings(client), "latitude": 47.376887, "longitude": 8.541694}
    saved = client.put("/api/wall/settings", json=body).json()
    assert (saved["latitude"], saved["longitude"]) == (47.38, 8.54)
    assert settings(client)["latitude"] == 47.38
    assert client.get("/api/wall/config").json()["screens"]["weather"] is True


def test_settings_need_a_login(client):
    assert client.get("/api/wall/settings").status_code == 401


def test_child_cannot_change(client, db):
    make_person(db, "Lea", pin="5678")
    db.commit()
    login(client, "Lea", "5678")
    assert client.get("/api/wall/settings").status_code == 403


def test_not_from_outside(client):
    login(client)
    body = settings(client)
    assert client.put("/api/wall/settings", json=body, headers=THROUGH_TUNNEL).status_code in (401, 403)


def test_bounds(client):
    login(client)
    base = settings(client)
    for change in (
        {"calendar_seconds": 4},
        {"clock_seconds": 601},
        {"photos_per_round": 21},
        {"hold_minutes": 0},
        {"night_from": "25:00"},
        {"night_style": "off"},
        {"theme": "neon"},
        {"latitude": 47.4, "longitude": None},
        {"latitude": 91, "longitude": 8},
        {"night_from": None},
    ):
        assert client.put("/api/wall/settings", json={**base, **change}).status_code == 422, change


def test_night_off(client):
    login(client)
    saved = client.put("/api/wall/settings", json={**settings(client), "night_from": None, "night_to": None}).json()
    assert (saved["night_from"], saved["night_to"]) == (None, None)
    assert client.get("/api/wall/config").json()["night_from"] is None


def test_wall_theme_saved(client):
    login(client)
    client.put("/api/wall/settings", json={**settings(client), "theme": "light", "night_style": "black"})
    c = client.get("/api/wall/config").json()
    assert (c["theme"], c["night_style"]) == ("light", "black")
