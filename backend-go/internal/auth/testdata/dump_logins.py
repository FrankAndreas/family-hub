"""Writes what the Python backend makes of logins, the expected values of the tests in internal/auth and internal/keys:
PUBLIC-TEST-KEY.pem (a signing key) and logins.json (its JWKS, two tokens, the Set-Cookie lines, cookies as read).

Every run makes a new key in a folder of its own and forgets the folder; no real key or database is read. The key is
public with this repository: it must never sign a real login.

    venv/bin/python backend-go/internal/auth/testdata/dump_logins.py
"""

import json
import os
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]
KEY_NOTE = """This key is for tests only, and public: it is committed to a public repository (made by dump_logins.py).
Never use it as a hub's signing-key.pem: anybody could log in with it.
"""
# Cookie headers a browser, another app on the domain or somebody playing with the login may send; each list is one
# request
COOKIE_HEADERS = [
    ["hub_session=a"],
    ["hub_session=a; hub_session=b"],
    ["hub_session=a", "hub_session=b"],
    ["hub_session=a; other=c", "other=d"],
    ["hub_session=a; hub_session="],
    ["hub_session=a; hub_session"],
    ["hub_session"],
    ["hub_session="],
    [""],
    [";;hub_session=a;"],
    ["  hub_session \t=  a b \t; other=c"],
    ["other=c;hub_session=a"],
    ["hub_session=a=b=="],
    ["=hub_session=a"],
    ["Hub_Session=a"],
    ["xhub_session=a; hub_session2=b"],
    ['hub_session="a"'],
    ['hub_session=" a "'],
    ['hub_session=""'],
    ['hub_session="'],
    ['hub_session="a'],
    ['hub_session=a"'],
    ['hub_session="a;b"'],
    ['hub_session="a; hub_session=b"'],
    [r'hub_session="a\"b\\c\d"'],
    [r'hub_session="\141\073\377\400\18"'],
    [r'hub_session="a\"'],
    [r"hub_session=\141"],
    ["hub_session=a,hub_session=b"],
]


def environment(folder: str) -> None:
    """The backend on a throwaway database and key, whatever the shell has set."""
    for name in ("COOKIE_DOMAIN", "COOKIE_INSECURE", "CF_TEAM_DOMAIN", "CF_AUDIENCE", "RESEND_API_KEY", "MAIL_FROM"):
        os.environ.pop(name, None)
    os.environ["DATABASE_URL"] = f"sqlite:///{folder}/hub.db"
    os.environ["DATA_DIR"] = folder
    os.environ["INITIAL_ADMIN_PIN"] = "1234"
    os.environ["HUB_PUBLIC_URL"] = "https://home.local.example.ch"
    sys.path[:0] = [str(ROOT / "backend"), str(ROOT / "tests")]


def cookies_set(domain: str, secure: bool, person: dict) -> dict:
    """The Set-Cookie lines of a login, a page load sent through the hub to renew the login, and a logout."""
    from fastapi.testclient import TestClient
    from helpers import APP_HEADER, all_set_cookies, login, set_cookie, signed

    from app import auth, config, forward_auth, pins
    from app.main import app

    os.environ["COOKIE_DOMAIN"] = domain
    os.environ["COOKIE_INSECURE"] = "0" if secure else "1"
    config.reload()
    client = TestClient(app, headers=APP_HEADER, base_url="https://home.local.example.ch")
    answer = login(client)
    found = {
        "session": set_cookie(answer, auth.COOKIE),
        "manage": set_cookie(answer, auth.MANAGE_COOKIE),
        "device": set_cookie(answer, pins.DEVICE_COOKIE),
    }
    ends_soon = signed({"typ": "session", "jti": "ends-soon", **person})
    gate = TestClient(app, cookies={auth.COOKIE: ends_soon}, follow_redirects=False)
    answer = gate.get("/api/apps/budget/forward-auth", headers={"Accept": "text/html"})
    found["renew_marker"] = set_cookie(answer, forward_auth.RENEW_MARKER)
    found["clear"] = all_set_cookies(client.post("/api/logout"))
    return {"domain": domain, "secure": secure, **found}


def cookie_read(headers: list[str]) -> dict:
    from starlette.requests import Request

    raw = [(b"cookie", header.encode("latin-1")) for header in headers]
    value = Request({"type": "http", "headers": raw}).cookies.get("hub_session")
    return {"headers": headers, "hub_session": value or ""}


def main() -> None:
    with tempfile.TemporaryDirectory() as folder:
        environment(folder)
        from helpers import budget_tile

        from app import auth, database, keys, main as hub, models

        hub.start()
        with database.SessionLocal() as db:
            admin = models.Person.by_name(db, "Admin")
            budget_tile(db, admin)
            made = int(time.time())
            session, manage = auth.issue_tokens(admin)
            person = {"sub": str(admin.id), "ver": admin.token_version}
        found = {
            "made": made,
            "kid": keys.signing_key()[1],
            "jwks": keys.jwks(),
            "session": {"token": session, "claims": auth.token_claims(session, "session")},
            "manage": {"token": manage, "claims": auth.token_claims(manage, "manage")},
            "set_cookie": [cookies_set(d, s, person) for d in ("", "local.example.ch") for s in (True, False)],
            "cookies_read": [cookie_read(headers) for headers in COOKIE_HEADERS],
        }
        pem = (Path(folder) / keys.FILE).read_text()
        database.engine.dispose()
    (HERE / "PUBLIC-TEST-KEY.pem").write_text(KEY_NOTE + pem)
    (HERE / "logins.json").write_text(json.dumps(found, indent=1) + "\n")


if __name__ == "__main__":
    main()
