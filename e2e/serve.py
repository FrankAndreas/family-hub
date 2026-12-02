"""The browser tests' backend: the hub as on the NAS, but with cheap PIN hashes (as in the backend tests), so the many
logins don't each wait a quarter of a second for bcrypt. Never used outside the tests."""

import functools
import json
import os
import threading
from datetime import date, datetime, timedelta
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import bcrypt
import uvicorn
from PIL import Image

bcrypt.gensalt = functools.partial(bcrypt.gensalt, rounds=4)

PLANNER_PORT = 8111


class FakePlanner(BaseHTTPRequestHandler):
    """The planner's /api/events and /api/calendars for the wall: a long title today, more events tomorrow than fit."""

    def do_GET(self):
        today = date.today()
        tomorrow = today + timedelta(days=1)

        def at(day, hour):
            return datetime(day.year, day.month, day.day, hour).astimezone().isoformat()

        if self.path.startswith("/api/calendars"):
            body: list = [{"id": 1, "color": "#2563eb"}]
        else:
            long_title = "Elternabend in der Schule mit einem Titel, der nie auf eine Zeile passt, auch nicht im Querformat"
            body = [{"title": long_title, "start": at(today, 18), "end": at(today, 19), "all_day": False, "calendar_ids": [1]}]
            body += [
                {"title": f"Termin {i}", "start": at(tomorrow, 8 + i), "end": at(tomorrow, 9 + i), "all_day": False,
                 "calendar_ids": [1]}
                for i in range(9)
            ]
        data = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    # The wall's calendar: a fake planner next to the backend (PLANNER_URL points here)
    server = HTTPServer(("127.0.0.1", PLANNER_PORT), FakePlanner)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    # The wall's photo frame: two photos in a fresh folder (PHOTO_DIR), one in a subfolder
    if os.environ.get("PHOTO_DIR"):
        for name, colour in (("one.jpg", "steelblue"), ("sub/two.jpg", "darkorange")):
            path = Path(os.environ["PHOTO_DIR"]) / name
            path.parent.mkdir(parents=True, exist_ok=True)
            Image.new("RGB", (800, 600), colour).save(path)
    # Started in backend/: the app is imported from there
    uvicorn.run("app.main:app", port=8110, app_dir=".")
