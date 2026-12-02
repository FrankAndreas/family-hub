"""The wall's endpoints: no login, home only, and only under the names in WALL_HOSTS (DNS rebinding)."""

import pytest

from helpers import THROUGH_TUNNEL

# Every endpoint the wall reads (they answer 404 or 200 here; the guard comes first)
ALL = [
    "/api/wall/config",
    "/api/wall/events",
    "/api/wall/weather",
    "/api/wall/photos",
    "/api/wall/photos/0123456789abcdef",
]

WALL = "/api/wall/config"


def test_wall_refused_through_tunnel(client):
    assert client.get(WALL, headers=THROUGH_TUNNEL).status_code == 403


def test_wall_open_without_login(client):
    assert client.get(WALL).status_code == 200


def test_wall_hosts_refuse_other_names(client, configure):
    configure(WALL_HOSTS="home.local.example.ch")
    refused = client.get(WALL, headers={"Host": "evil.example"})
    assert refused.status_code == 400
    assert refused.json()["detail"] == "bad_host"
    assert client.get(WALL, headers={"Host": "HOME.local.example.ch:443"}).status_code == 200


def test_wall_hosts_leave_session_alone(client, configure):
    configure(WALL_HOSTS="home.local.example.ch")
    assert client.get("/api/session", headers={"Host": "192.168.1.5"}).status_code == 200


def test_wall_settings_read_from_environment(configure):
    from app import config

    configure(PLANNER_URL="http://192.168.1.5:8090/", PHOTO_DIR="/photos", WALL_HOSTS=" a.example , b.example ")
    found = config.settings()
    assert found.planner_url == "http://192.168.1.5:8090"
    assert str(found.photo_dir) == "/photos"
    assert found.wall_hosts == ("a.example", "b.example")


@pytest.mark.parametrize("path", ALL)
def test_every_wall_endpoint_refused_through_tunnel(client, path):
    assert client.get(path, headers=THROUGH_TUNNEL).status_code == 403


@pytest.mark.parametrize("path", ALL)
def test_every_wall_endpoint_refuses_other_names(client, configure, path):
    configure(WALL_HOSTS="home.local.example.ch")
    refused = client.get(path, headers={"Host": "evil.example"})
    assert (refused.status_code, refused.json()["detail"]) == (400, "bad_host")
