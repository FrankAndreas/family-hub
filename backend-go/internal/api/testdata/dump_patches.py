"""Writes patches.json: what the Python backend makes of "not sent", null and a value in each field of a change of a
person, of one's own look and of a new person. The expected values of TestNullAndMissingInAPatch in internal/api.

Each case runs on a fresh throwaway database with invented people.

    venv/bin/python backend-go/internal/api/testdata/dump_patches.py
"""

import functools
import json
import os
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]
# Both people before each case; the Admin is the one who asks
EVERYTHING = {"color": "#112233", "language": "en", "theme": "light"}
ADMIN = {**EVERYTHING, "email": "admin@example.org"}
LENA = {**EVERYTHING, "email": "lena@example.org"}
WAITING = {"email": None, "email_pending": "new@example.org"}

VALUES = {
    "name": "Lea",
    "current_pin": "1234",
    "role": "PARENT",
    "active": False,
    "email": "other@example.org",
    "color": "#445566",
    "language": "de",
    "theme": "pastel",
}


def cases() -> list[dict]:
    from app import schemas

    found = []

    def case(request: str, body: dict, **before) -> None:
        found.append({"request": request, "before": before, "body": body})

    for request, model in (("PATCH /api/people/2", schemas.PersonPatch), ("PATCH /api/me", schemas.MePatch)):
        case(request, {})
        for field in model.model_fields:
            case(request, {field: None})
            case(request, {field: VALUES[field]})
    case("PATCH /api/people/2", {"email": None}, **WAITING)
    case("PATCH /api/people/2", {"name": "Lea"}, **WAITING)
    # One's own address needs the PIN, also to clear it; one that only waits doesn't
    for body in ({}, {"current_pin": None}, {"current_pin": "1234"}):
        case("PATCH /api/people/1", {"email": None, **body})
        case("PATCH /api/people/1", {"email": "other@example.org", **body})
    case("PATCH /api/people/1", {"email": None}, **WAITING)
    new = {"name": "Mia", "pin": "5678"}
    case("POST /api/people", new)
    for field in schemas.PersonIn.model_fields:
        case("POST /api/people", {**new, field: None})
        if field not in new:
            case("POST /api/people", {**new, field: VALUES[field]})
    return found


def answer(case: dict) -> dict:
    from fastapi.testclient import TestClient
    from helpers import APP_HEADER, login, make_person

    from app import database, models
    from app.main import app
    from app.seed import seed_admin

    models.Base.metadata.drop_all(bind=database.engine)
    models.Base.metadata.create_all(bind=database.engine)
    with database.SessionLocal() as db:
        seed_admin(db)
        make_person(db, "Lena")
        for person_id, fields in ((1, ADMIN), (2, LENA)):
            # What else is there before is about the person changed
            more = case["before"] if case["request"].endswith(f"/{person_id}") else {}
            for name, value in {**fields, **more}.items():
                setattr(db.get(models.Person, person_id), name, value)
        db.commit()
    client = TestClient(app, headers=APP_HEADER)
    login(client)
    method, path = case["request"].split()
    response = client.request(method, path, json=case["body"])
    # Of a refused body only the status matters
    return {**case, "status": response.status_code, "answer": None if response.status_code == 422 else response.json()}


def main() -> None:
    import bcrypt

    bcrypt.gensalt = functools.partial(bcrypt.gensalt, rounds=4)
    for name in ("COOKIE_DOMAIN", "CF_TEAM_DOMAIN", "CF_AUDIENCE", "RESEND_API_KEY", "MAIL_FROM", "HUB_PUBLIC_URL"):
        os.environ.pop(name, None)
    with tempfile.TemporaryDirectory() as folder:
        os.environ.update(
            DATABASE_URL=f"sqlite:///{folder}/hub.db",
            DATA_DIR=folder,
            INITIAL_ADMIN_PIN="1234",
            COOKIE_INSECURE="1",
            DEFAULT_LANGUAGE="de",
        )
        sys.path[:0] = [str(ROOT / "backend"), str(ROOT / "tests")]
        from app import database

        found = [answer(case) for case in cases()]
        database.engine.dispose()
    lines = ",\n".join(" " + json.dumps(case) for case in found)
    (HERE / "patches.json").write_text(f"[\n{lines}\n]\n")


if __name__ == "__main__":
    main()
