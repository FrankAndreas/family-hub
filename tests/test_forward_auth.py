"""The gate in front of an app that has no hub login of its own (Caddy forward_auth): who is asking, and may they."""

from datetime import timedelta
from urllib.parse import quote

from helpers import THROUGH_TUNNEL, bearer, chat_tile, make_person, outside, set_cookie, token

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


def test_names_drop_control_characters():
    assert forward_auth.header_name("Li\r\nX-Evil: 1") == "LiX-Evil: 1"
    assert forward_auth.header_name("\x7f\x00") is None


PAGE = {"Accept": "text/html,application/xhtml+xml", "X-Forwarded-Method": "GET", "X-Forwarded-Uri": "/c/abc?x=1"}
HUB = "https://home.local.example.ch"
CHAT = "https://chat.local.example.ch"


def test_a_page_load_without_login_goes_to_the_hub(client, db, configure):
    configure(HUB_PUBLIC_URL=HUB)
    chat_tile(db)
    r = client.get(URL, headers=PAGE, follow_redirects=False)
    assert r.status_code == 302
    assert r.headers["location"] == f"{HUB}/?next=" + quote(f"{CHAT}/c/abc?x=1", safe="")


def test_no_redirect_for_fetches_posts_or_without_hub_url(client, db, configure):
    configure(HUB_PUBLIC_URL=HUB)
    chat_tile(db)
    for headers in (
        {**PAGE, "Accept": "application/json"},
        {**PAGE, "X-Forwarded-Method": "POST"},
        {**PAGE, "Upgrade": "websocket"},
    ):
        assert client.get(URL, headers=headers, follow_redirects=False).status_code == 401
    configure(HUB_PUBLIC_URL="")
    assert client.get(URL, headers=PAGE, follow_redirects=False).status_code == 401


def test_no_redirect_from_outside(client, db, configure, access):
    configure(HUB_PUBLIC_URL=HUB)
    chat_tile(db)
    assert client.get(URL, headers={**PAGE, **THROUGH_TUNNEL}, follow_redirects=False).status_code == 401


def test_next_stays_on_the_chat(client, db, configure):
    configure(HUB_PUBLIC_URL=HUB)
    chat_tile(db)
    for uri in ("https://evil.example/x", "//evil.example/x", None):
        headers = {k: v for k, v in PAGE.items() if k != "X-Forwarded-Uri"}
        if uri is not None:
            headers["X-Forwarded-Uri"] = uri
        r = client.get(URL, headers=headers, follow_redirects=False)
        assert r.headers["location"] == f"{HUB}/?next=" + quote(f"{CHAT}/", safe="")


def test_a_login_in_its_last_week_goes_through_the_hub_once(client, db, configure, monkeypatch):
    configure(HUB_PUBLIC_URL=HUB)
    lena = make_person(db, "Lena")
    tile = chat_tile(db, lena)
    log_in(client, lena)
    # A fresh login: straight through, nothing set
    r = client.get(URL, headers=PAGE, follow_redirects=False)
    assert r.status_code == 200
    assert "set-cookie" not in r.headers
    monkeypatch.setattr(auth, "TOKEN_LIFETIME", timedelta(days=7) - timedelta(minutes=1))
    log_in(client, lena)
    # A fetch isn't sent away
    assert client.get(URL, headers={**PAGE, "Accept": "application/json"}, follow_redirects=False).status_code == 200
    db.get(models.TileAccess, (tile.id, lena.id)).last_used_at = None
    db.commit()
    r = client.get(URL, headers=PAGE, follow_redirects=False)
    assert r.status_code == 302
    assert r.headers["location"] == f"{HUB}/?next=" + quote(f"{CHAT}/c/abc?x=1", safe="")
    cookie = set_cookie(r, forward_auth.RENEW_MARKER)
    assert "Max-Age=86400" in cookie and "HttpOnly" in cookie and "Path=/" in cookie
    assert "Domain" not in cookie
    assert db.get(models.TileAccess, (tile.id, lena.id)).last_used_at is not None
    client.cookies.set(forward_auth.RENEW_MARKER, "1")
    r = client.get(URL, headers=PAGE, follow_redirects=False)
    assert r.status_code == 200
    assert r.headers["x-hub-user"] == f"person-{lena.id}@hub.local"


def test_sends_the_persons_theme(client, db):
    lena = make_person(db, "Lena")
    lena.theme = "pastel"
    db.commit()
    chat_tile(db, lena)
    log_in(client, lena)
    assert client.get(URL).headers["x-hub-theme"] == "pastel"


def test_sends_the_default_theme_when_none_picked(client, db):
    lena = make_person(db, "Lena")
    chat_tile(db, lena)
    log_in(client, lena)
    assert client.get(URL).headers["x-hub-theme"] == "aurora"


def test_no_theme_without_access(client, db):
    lena = make_person(db, "Lena")
    chat_tile(db)
    log_in(client, lena)
    r = client.get(URL)
    assert r.status_code == 403
    assert "x-hub-theme" not in r.headers
