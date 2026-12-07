"""The gate in front of an app that has no hub login of its own (Caddy forward_auth): who is asking, and may they."""

from helpers import THROUGH_TUNNEL, bearer, chat_tile, make_person, outside, token

from app import auth, forward_auth, models

URL = "/api/apps/chat/forward-auth"
CHAT_AUD = "c" * 64


class _Request:
    """Just what the route reads of a request."""

    def __init__(self, cookies):
        self.cookies, self.headers = cookies, {}


def log_in(client, person):
    client.cookies.set(auth.COOKIE, auth.issue_tokens(person)[0])


def test_a_logged_in_person_with_access(client, db, configure):
    configure(COOKIE_DOMAIN="local.example.ch")
    lena = make_person(db, "Lena")
    chat_tile(db, lena)
    log_in(client, lena)
    r = client.get(URL)
    assert r.status_code == 200
    assert r.text == ""
    assert r.headers["x-hub-user"] == f"person-{lena.id}@local.example.ch"
    assert r.headers["x-hub-name"] == "Lena"


def test_without_cookie_domain(client, db, configure):
    configure(COOKIE_DOMAIN=None)
    lena = make_person(db, "Lena")
    chat_tile(db, lena)
    log_in(client, lena)
    assert client.get(URL).headers["x-hub-user"] == f"person-{lena.id}@hub.local"


def test_open_webuis_own_bearer_is_ignored(client, db):
    lena = make_person(db, "Lena")
    chat_tile(db, lena)
    log_in(client, lena)
    assert client.get(URL, headers=bearer("garbage")).status_code == 200
    # A Bearer is never a login here, not even a valid hub token
    client.cookies.clear()
    assert client.get(URL, headers=bearer(auth.issue_tokens(lena)[0])).status_code == 401


def test_no_access(client, db):
    lena, max_ = make_person(db, "Lena"), make_person(db, "Max")
    chat_tile(db, lena)
    log_in(client, max_)
    r = client.get(URL)
    assert r.status_code == 403
    assert "x-hub-user" not in r.headers


def test_unknown_key(client, db):
    lena = make_person(db, "Lena")
    chat_tile(db, lena)
    log_in(client, lena)
    assert client.get("/api/apps/nope/forward-auth").status_code == 404


def test_not_logged_in(client, db):
    chat_tile(db, make_person(db, "Lena"))
    r = client.get(URL)
    assert r.status_code == 401
    assert "x-hub-user" not in r.headers


def test_ended_logins(client, db):
    lena = make_person(db, "Lena")
    chat_tile(db, lena)
    log_in(client, lena)
    assert client.get(URL).status_code == 200
    client.post("/api/logout")
    assert client.get(URL).status_code == 401

    log_in(client, lena)
    assert client.get(URL).status_code == 200
    lena.token_version += 1
    db.commit()
    assert client.get(URL).status_code == 401

    log_in(client, lena)
    assert client.get(URL).status_code == 200
    lena.active = False
    db.commit()
    assert client.get(URL).status_code == 401


def test_from_outside(client, db, access):
    mama = make_person(db, "Mama", role="PARENT", email="mama@example.ch")
    chat_tile(db, mama)
    r = client.get(URL, headers=outside(token()))
    assert r.status_code == 200
    assert r.headers["x-hub-user"] == f"person-{mama.id}@hub.local"
    # Through the tunnel a hub login counts for nothing
    log_in(client, mama)
    assert client.get(URL, headers=THROUGH_TUNNEL).status_code == 401


def test_outside_with_the_tiles_own_audience(client, db, access):
    mama = make_person(db, "Mama", role="PARENT", email="mama@example.ch")
    chat_tile(db, mama, cf_audience=CHAT_AUD)
    assert client.get(URL, headers=outside(token())).status_code == 401
    assert client.get(URL, headers=outside(token(aud=CHAT_AUD))).status_code == 200


def test_counts_as_use(client, db):
    lena = make_person(db, "Lena")
    tile = chat_tile(db, lena)
    log_in(client, lena)
    assert client.get(URL).status_code == 200
    assert db.get(models.TileAccess, (tile.id, lena.id)).last_used_at is not None


def test_names_outside_latin1(client, db):
    mia, blossom, jurg = make_person(db, "Mia 🌸"), make_person(db, "🌸"), make_person(db, "Jürg")
    chat_tile(db, mia, blossom, jurg)
    log_in(client, mia)
    assert client.get(URL).headers["x-hub-name"] == "Mia"
    log_in(client, blossom)
    r = client.get(URL)
    assert r.status_code == 200
    assert "x-hub-name" not in r.headers
    # Sent as latin-1 bytes (the test client can't read those back, so look at what the route builds)
    assert forward_auth.header_name("Jürg") == "Jürg"
    response = forward_auth.forward_auth("chat", _Request({auth.COOKIE: auth.issue_tokens(jurg)[0]}), db)
    assert (b"x-hub-name", "Jürg".encode("latin-1")) in response.raw_headers


def test_texts_follow_the_default_language(client, db, configure):
    assert client.get(URL).text == "Unbekannte App."
    chat_tile(db, make_person(db, "Lena"))
    assert client.get(URL).text == "Nicht angemeldet."
    configure(DEFAULT_LANGUAGE="en")
    assert client.get(URL).text == "Not logged in."
