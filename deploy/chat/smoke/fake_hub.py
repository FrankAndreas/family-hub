"""Stand-ins for the smoke test of the chat gate (run.sh), stdlib only.

python fake_hub.py hub   the hub's forward-auth: 200 with X-Hub-User for the cookie hub_session=ok, 200 with a latin-1
                         name for jurg, 302 to the hub's login for renew, else 401 "nope"
python fake_hub.py echo  Open WebUI: answers with the request headers it got, as JSON, and logs each request line
"""

import json
import sys
from http.cookies import SimpleCookie
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

FORWARD_AUTH = "/api/apps/chat/forward-auth"


class Hub(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != FORWARD_AUTH:
            self.answer(404, b"unknown path")
            return
        cookie = SimpleCookie(self.headers.get("Cookie", ""))
        if "hub_session" in cookie and cookie["hub_session"].value == "ok":
            self.answer(200, b"", {"X-Hub-User": "person-1@hub.local", "X-Hub-Name": "Anna"})
        elif "hub_session" in cookie and cookie["hub_session"].value == "jurg":
            # send_header writes str as latin-1 bytes, as the hub does for a name with an umlaut; the echo reads them as latin-1
            self.answer(200, b"", {"X-Hub-User": "person-2@hub.local", "X-Hub-Name": "Jürg"})
        elif "hub_session" in cookie and cookie["hub_session"].value == "renew":
            self.answer(
                302,
                b"",
                {
                    "Location": "https://home.local.example.ch/?next=x",
                    "Set-Cookie": "hub_renew_tried=1; Max-Age=86400; Path=/; HttpOnly",
                },
            )
        else:
            self.answer(401, b"nope")

    def answer(self, status, body, headers=None):
        self.send_response(status)
        for name, value in (headers or {}).items():
            self.send_header(name, value)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class Echo(BaseHTTPRequestHandler):
    def do_GET(self):
        print(f"ECHO {self.command} {self.path}", flush=True)
        body = json.dumps({"path": self.path, "headers": list(self.headers.items())}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


if __name__ == "__main__":
    role, port = {"hub": (Hub, 8000), "echo": (Echo, 8080)}[sys.argv[1]]
    ThreadingHTTPServer(("0.0.0.0", port), role).serve_forever()
