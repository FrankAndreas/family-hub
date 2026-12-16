"""The contract check's API session (scripts/contract-check.sh starts the stand-ins and both backends, then runs this, a
mode at a time):

  fakes    runs until it is stopped: Cloudflare Access, Open-Meteo and Resend with a certificate made here, and the proxy
           both backends use for every address. It lets nothing out: only these names and the planner's lead somewhere, to
           the stand-ins; every request is written down, any other address is refused
  session  the same session against each backend on fresh data; compares the answers, the mails, the requests to
           other servers and at last the databases. Then keeps what `swapped` needs
  swapped  each backend runs on the other's data: people, tiles, app access and wall settings are the same, everyone
           logs in with their PIN (but the one with a blank name, who never can), a lock is still on, an ended login stays
           ended, and each reads the other's key and tokens
  mails    the hub sends its mails instead of writing them to a file: to the stand-in, through the proxy
  bare     the hub without mails, photos, Cloudflare and public address, in German, with a planner that can't be reached;
           at last with a broken database. Then checks that all modes together met every route and every refusal code

Compared are the status, all headers but IGNORED_HEADERS, cookies by their attributes and the body (JSON by its values,
0 is not False and 1 not 1.0); the mails; the requests to other servers with all their headers and bodies (`mails` sends
one mail of each kind in each language, to a stand-in for Resend); and all rows of the databases. The answers that differ
on purpose are in ALLOWED, those the owner has yet to decide about in UNDECIDED: each for named steps, with exactly these
two answers; one that no longer occurs fails the check. STORED and ASKED are the same for the databases and the requests.
Nothing here reads backend/data; all people are invented.

Not compared, or not exactly:
  - a 422 only by its status and that its detail is a list; Go's must not repeat what was sent
  - the content length of JSON (it must be right, the spaces may differ; a HEAD's isn't looked at), and the values of a
    photo's ETag and Last-Modified where both have them
  - login tokens by their claims: `jti` and `sid` are numbered in the order they appear (so a renewed login must keep its
    own), `rev` must be new each time, `exp` may be off by 5 s, the signature must be the published key's
  - other secrets (devices, the tokens in links) only by their form; a cleared cookie's Expires only by being over
  - photos by format, size (± 1 px), four corner colours (± 12 of 255), colour profile and that no metadata is left; their
    ids in any order, which is random
  - a time in an answer only by lying within this check; the minutes of the lock that began before the swap by being 1 to 15
  - in the databases: PINs by their hash's kind and cost, other hashes and a login's jti by their form (not which login it
    is of), times by lying within the last hour, the end of an ended login by the hour, `locked_until` rounded up to 15
    minutes
  - the texts of the mails in the file, their recipients and subjects; sender, HTML and the request only of those sent
  - the JSON in a request to another server by its values, not byte by byte; in it `#token=` (a link's secret) is
    replaced, and the request's content length once it is right. The same `#token=` in the mails in the file
  - the bare hub's attempt to reach its planner: the address is a closed port, so nobody writes it down
  - the order in which a request's headers come, and connections themselves (TLS, reuse)
  - the logs, which are only searched for secrets
"""

import argparse
import base64
import hashlib
import http.client
import http.server
import io
import json
import re
import select
import socket
import sqlite3
import ssl
import sys
import threading
import time
from collections import Counter
from datetime import datetime, timedelta, timezone
from pathlib import Path

import jwt
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec, ed25519, rsa
from PIL import Image, ImageCms

DIFFERENT = 3  # the exit status when answers differ; 1 is Python's for a crash
ROOT = Path(__file__).resolve().parent.parent
HOST = "home.local.example.org"
# The names of the stand-ins: only the proxy knows where they are
TEAM, METEO, RESEND, PLANNER = "team.example.org", "api.open-meteo.com", "api.resend.com", "planner.example.org"
PYTHON_AGENT = f"Python-urllib/{sys.version_info.major}.{sys.version_info.minor}"
RESEND_KEY = "re_invented_for_the_contract_check"
AUDIENCE, CHAT_AUDIENCE = "a" * 64, "c" * 64
APP = {"X-Requested-With": "hub"}
TUNNEL = {"Cf-Connecting-Ip": "203.0.113.7"}
ADMIN_PIN, PIN, NEW_PIN, WRONG_PIN = "8305", "2746", "9152", "6093"
DAY = 86400


# --- stand-ins ---------------------------------------------------------------------------------------------------


def make_certificate(state):
    key = ec.generate_private_key(ec.SECP256R1())
    name = x509.Name([x509.NameAttribute(x509.NameOID.COMMON_NAME, "contract check")])
    now = datetime.now(timezone.utc)
    certificate = (
        x509.CertificateBuilder().subject_name(name).issuer_name(name).public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - timedelta(hours=1)).not_valid_after(now + timedelta(days=1))
        .add_extension(x509.SubjectAlternativeName([*(x509.DNSName(host) for host in (TEAM, METEO, RESEND))]), False)
        .add_extension(x509.BasicConstraints(ca=True, path_length=None), True)
        .sign(key, hashes.SHA256())
    )
    (state / "tls-key.pem").write_bytes(pem(key))
    (state / "ca.pem").write_bytes(certificate.public_bytes(serialization.Encoding.PEM))


def pem(key):
    return key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption())


def fakes(state, tls_port, planner_port, proxies):
    make_certificate(state)
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    (state / "cloudflare-key.pem").write_bytes(pem(key))
    jwk = json.loads(jwt.algorithms.RSAAlgorithm.to_jwk(key.public_key())) | {"kid": "contract", "alg": "RS256", "use": "sig"}
    today = datetime.now().date()
    weather = {
        "latitude": 47.38, "current": {"time": "x", "temperature_2m": 21.0, "weather_code": 3},
        "daily": {
            "time": [(today + timedelta(days=i)).isoformat() for i in range(4)], "weather_code": [3, 61, 0, None],
            "temperature_2m_max": [24.5, 19, -0.0, 1e1], "temperature_2m_min": [12.25, 9.0, -3.5, None],
            "precipitation_probability_max": [0, 85, None, 100],
        },
    }

    def note(what):
        with (state / "outside.jsonl").open("a") as file:
            file.write(json.dumps(what) + "\n")

    class Quiet(http.server.BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

    def noted(handler, url):
        """The whole request; returns its body."""
        body = handler.rfile.read(int(handler.headers.get("Content-Length") or 0)).decode()
        headers = {}
        for name, value in handler.headers.items():
            headers[name.lower()] = f"{headers[name.lower()]} | {value}" if name.lower() in headers else value
        note({"method": handler.command, "url": url, "headers": headers, "body": body})

    def send(handler, status, data):
        handler.send_response(status)
        handler.send_header("Content-Type", "application/json")
        handler.send_header("Content-Length", str(len(data)))
        handler.end_headers()
        handler.wfile.write(data)

    class Servers(Quiet):
        def do_GET(self):
            host = self.headers["Host"]
            noted(self, f"https://{host}{self.path}")
            answer = {(TEAM, "/cdn-cgi/access/certs"): {"keys": [jwk], "public_certs": []}}.get((host, self.path))
            if host == METEO and self.path.startswith("/v1/forecast?"):
                answer = weather
            send(self, 200 if answer else 404, json.dumps(answer or {}).encode())

        def do_POST(self):
            noted(self, f"https://{self.headers['Host']}{self.path}")
            known = (self.headers["Host"], self.path) == (RESEND, "/emails")
            send(self, 200 if known else 404, b'{"id": "invented"}' if known else b"{}")

    class Proxy(Quiet):
        def do_CONNECT(self):
            if self.path not in (f"{TEAM}:443", f"{METEO}:443", f"{RESEND}:443"):
                note({"refused": self.path})
                self.send_error(403)
                return
            with socket.create_connection(("127.0.0.1", tls_port)) as there:
                self.send_response(200)
                self.end_headers()
                while True:
                    ready, _, _ = select.select([self.connection, there], [], [], 30)
                    for side in ready:
                        data = side.recv(65536)
                        if not data:
                            return
                        (there if side is self.connection else self.connection).sendall(data)
                    if not ready:
                        return

        def do_GET(self):
            if not self.path.startswith(f"http://{PLANNER}/"):
                note({"refused": self.path})
                self.send_error(403)
                return
            noted(self, self.path)
            planner = http.client.HTTPConnection("127.0.0.1", planner_port, timeout=10)
            planner.request("GET", self.path.removeprefix(f"http://{PLANNER}"))
            answer = planner.getresponse()
            send(self, answer.status, answer.read())
            planner.close()

        def do_POST(self):
            note({"refused": self.path})
            self.send_error(403)

    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(state / "ca.pem", state / "tls-key.pem")
    servers = http.server.ThreadingHTTPServer(("127.0.0.1", tls_port), Servers)
    servers.socket = context.wrap_socket(servers.socket, server_side=True)
    for server in (servers, *(http.server.ThreadingHTTPServer((host, int(port)), Proxy) for host, port in (p.split(":") for p in proxies))):
        threading.Thread(target=server.serve_forever).start()


def asked_outside(state):
    path = state / "outside.jsonl"
    return [json.loads(line) for line in path.read_text().splitlines()] if path.exists() else []


# --- photos ------------------------------------------------------------------------------------------------------

CORNERS = ((200, 30, 30), (30, 160, 60), (30, 60, 200), (220, 200, 40))


def make_photos(folder):
    """Invented pictures: four areas of one colour each, so a turned or wrongly coloured one is noticed."""

    def picture(width, height, mode="RGB"):
        image = Image.new("RGB", (width, height))
        for i, colour in enumerate(CORNERS):
            x, y = (i % 2) * (width // 2), (i // 2) * (height // 2)
            image.paste(colour, (x, y, width if i % 2 else width // 2, height if i // 2 else height // 2))
        return image.convert(mode)

    def save(image, name, **options):
        path = folder / name
        path.parent.mkdir(parents=True, exist_ok=True)
        image.save(path, **options)

    exif = Image.Exif()
    exif[0x0112] = 6  # lying, to be turned
    exif[0x010F] = "Camera Muster"
    exif.get_ifd(0x8825)[1] = "N"
    profile = ImageCms.ImageCmsProfile(ImageCms.createProfile("sRGB")).tobytes()
    save(picture(3001, 1000), "Ferien 2026/gedreht.jpg", exif=exif, icc_profile=profile)
    save(picture(2500, 2500), "Ferien 2026/Zürich.JPG")
    save(picture(300, 200), "klein.png")
    save(picture(2000, 1000, "L"), "grau.jpeg")
    save(picture(1921, 1441, "CMYK"), "cmyk.jpg")
    save(picture(640, 480), "web.webp", lossless=True)
    clear = picture(400, 300, "RGBA")
    clear.putalpha(0)
    save(clear, "durchsichtig.png")
    save(picture(400, 300), "Film.GIF")
    save(picture(400, 300), "in Wahrheit ein GIF.jpg", format="GIF")
    for hidden in ("@eaDir/x.jpg", ".hidden/h.jpg", "#recycle/y.jpg", ".h.jpg"):
        save(picture(100, 100), hidden)
    (folder / "kaputt.jpg").write_bytes(b"not a photo")
    half = (folder / "Ferien 2026/Zürich.JPG").read_bytes()
    (folder / "halb.jpg").write_bytes(half[: len(half) // 2])
    (folder / "notiz.txt").write_text("no photo")


def photo_id(relative):
    return hashlib.sha256(relative.encode()).hexdigest()[:16]


PHOTOS = {
    "turned": "Ferien 2026/gedreht.jpg", "large": "Ferien 2026/Zürich.JPG", "small": "klein.png", "grey": "grau.jpeg",
    "cmyk": "cmyk.jpg", "webp": "web.webp", "transparent": "durchsichtig.png", "gif named jpg": "in Wahrheit ein GIF.jpg",
    "gif": "Film.GIF", "broken": "kaputt.jpg", "half": "halb.jpg", "thumbnail folder": "@eaDir/x.jpg",
}


def look_of(data):
    """What is compared of a photo: its format, size, corner colours, colour profile and that no metadata is left."""
    with Image.open(io.BytesIO(data)) as image:
        w, h = image.size
        rgb = image.convert("RGB")
        spots = ((w // 8, h // 8), (w - 1 - w // 8, h // 8), (w // 8, h - 1 - h // 8), (w - 1 - w // 8, h - 1 - h // 8))
        return {
            "format": image.format, "mode": image.mode, "size": [w, h],
            "corners": [list(rgb.getpixel(spot)) for spot in spots], "metadata": bool(image.getexif()),
            "profile": hashlib.sha256(image.info.get("icc_profile") or b"").hexdigest(),
        }


# --- requests ----------------------------------------------------------------------------------------------------

# Of the connection and the server's name, not of the answer
IGNORED_HEADERS = {"date", "server", "connection", "transfer-encoding"}


class Browser:
    """One device's cookies."""

    def __init__(self, **cookies):
        self.cookies = dict(cookies)

    def copy(self):
        return Browser(**self.cookies)

    def without(self, *names):
        return Browser(**{k: v for k, v in self.cookies.items() if k not in names})

    def take(self, line):
        first, *attributes = [part.strip() for part in line.split(";")]
        name, value = first.split("=", 1)
        if any(a.lower() == "max-age=0" for a in attributes):
            self.cookies.pop(name, None)
        else:
            self.cookies[name] = value

    @property
    def token(self):
        return self.cookies["hub_session"]


def claims_of(token):
    return jwt.decode(token, options={"verify_signature": False})


class Session:
    """One backend's run: every answer is recorded under its step's name."""

    def __init__(self, host, port, data, state, outbox):
        """outbox: the file this backend writes its mails to; None: it sends them, to the stand-in."""
        self.host, self.port, self.data, self.state, self.outbox = host, port, data, state, outbox
        self.asked_before = len(asked_outside(state))
        self.records, self.secrets, self.mails_read = [], set(), 0

    def raw(self, method, path, body=None, headers=None):
        """(status, headers as pairs, body): the headers are sent as they are, also two of one name."""
        connection = http.client.HTTPConnection(self.host, self.port, timeout=60)
        try:
            pairs = list((headers or {}).items()) if isinstance(headers, dict) else list(headers or [])
            names = {k.lower() for k, _ in pairs}
            connection.putrequest(method, path, skip_host="host" in names, skip_accept_encoding=True)
            for name, value in pairs:
                connection.putheader(name, value.encode("latin-1") if isinstance(value, str) else value)
            if body is not None:
                connection.putheader("Content-Length", str(len(body)))
            connection.endheaders(body)
            answer = connection.getresponse()
            return answer.status, answer.getheaders(), answer.read()
        finally:
            connection.close()

    def call(self, step, method, path, body=None, who=None, headers=None, app=True, content_type="application/json"):
        """who: a Browser, whose cookies are sent and changed. body: a value for JSON, or bytes as they are. app: changes
        carry the header of the hub's own page."""
        sent = [("Host", HOST)]
        if app and method not in ("GET", "HEAD", "OPTIONS"):
            sent += APP.items()
        if who and who.cookies:
            sent.append(("Cookie", "; ".join(f"{k}={v}" for k, v in who.cookies.items())))
        if body is not None:
            body = body if isinstance(body, bytes) else json.dumps(body).encode()
            if content_type:
                sent.append(("Content-Type", content_type))
        for name, value in headers.items() if isinstance(headers, dict) else headers or []:
            sent = [(k, v) for k, v in sent if k != "Host" or name != "Host"] + [(name, value)]
        status, pairs, answer = self.raw(method, path, body, sent)
        record = {"step": step, "method": method, "path": path.split("?")[0], "status": status, "headers": {}, "cookies": []}
        for name, value in pairs:
            name = name.lower()
            if name == "set-cookie":
                record["cookies"].append(value)
                if who is not None:
                    who.take(value)
            elif name in record["headers"]:
                record["headers"][name] += " | " + value
            elif name not in IGNORED_HEADERS:
                record["headers"][name] = value
        record["at"] = time.time()
        kind = record["headers"].get("content-type", "")
        if kind.startswith("image/") and status != 200:
            record["body"] = f"<{len(answer)} bytes>"
        elif kind.startswith("image/"):
            record["photo"] = look_of(answer)
            record["headers"]["content-length"] = record["headers"].get("content-length") == str(len(answer)) or "wrong"
        elif kind.startswith("application/json") and answer:
            record["body"] = json.loads(answer)
            # JSON may be written with other spaces: its values are compared instead
            if record["headers"].pop("content-length", str(len(answer))) != str(len(answer)):
                record["headers"]["content-length"] = "wrong"
        else:
            record["body"] = answer.decode("utf-8")
        record["sent"] = body.decode("latin-1") if body else ""
        record["answer"] = answer.decode("latin-1") if not kind.startswith("image/") else ""
        for token in (who.cookies.values() if who else ()):
            self.secrets.add(token)
        self.records.append(record)
        return record.get("body")

    def status(self):
        return self.records[-1]["status"]

    def login(self, step, name, pin=PIN, who=None, **more):
        browser = Browser() if who is None else who
        self.call(step, "POST", "/api/login", {"name": name, "pin": pin}, who=browser, **more)
        return browser

    # Logins of an age of one's choice, signed with the hub's own key
    def key(self):
        return serialization.load_pem_private_key((self.data / "signing-key.pem").read_bytes(), None)

    def aged(self, browser, seconds_left, **changes):
        """This login as it will be when it has so long to live."""
        key, out = self.key(), {}
        for cookie, token in browser.cookies.items():
            if cookie in ("hub_session", "hub_manage"):
                claims = claims_of(token) | {"exp": int(time.time()) + seconds_left} | changes
                token = jwt.encode(claims, key, algorithm="EdDSA", headers={"kid": jwt.get_unverified_header(token)["kid"]})
            out[cookie] = token
        return Browser(**out)

    # Mails
    def mails(self):
        if self.outbox is None:
            return [json.loads(a["body"]) for a in self.asked() if a["url"] == f"https://{RESEND}/emails"]
        return [json.loads(line) for line in self.outbox.read_text().splitlines()] if self.outbox.exists() else []

    def asked(self):
        """What this backend asked other servers for, if the other one did nothing since this began."""
        return [a for a in asked_outside(self.state)[self.asked_before:] if "url" in a]

    def link(self, page):
        """The token in the next mail, which must be for this page."""
        for _ in range(100):
            mails = self.mails()
            if len(mails) > self.mails_read:
                mail = mails[self.mails_read]
                self.mails_read += 1
                found = re.search(rf"https://{HOST}/{page}#token=(\S+)", mail["text"])
                if not found:
                    sys.exit(f"the next mail has no {page} link: {mail['subject']}")
                self.secrets.add(found[1])
                return found[1]
            time.sleep(0.1)
        sys.exit(f"no mail with a {page} link came")


class Cloudflare:
    def __init__(self, state):
        self.key = serialization.load_pem_private_key((state / "cloudflare-key.pem").read_bytes(), None)

    def token(self, email, key=None, algorithm="RS256", kid="contract", drop=(), **changes):
        claims = {
            "aud": [AUDIENCE], "email": email, "exp": int(time.time()) + 3600, "iat": int(time.time()) - 5,
            "iss": f"https://{TEAM}", "type": "app",
        } | changes
        for name in drop:
            del claims[name]
        return jwt.encode(claims, key or self.key, algorithm=algorithm, headers={"kid": kid} if kid else None)

    def headers(self, email, **more):
        return TUNNEL | {"Cf-Access-Jwt-Assertion": self.token(email, **more)}


# --- the session -------------------------------------------------------------------------------------------------

WALL = {
    "latitude": None, "longitude": None, "calendar_seconds": 20, "clock_seconds": 10, "photo_seconds": 6,
    "photos_per_round": 3, "hold_minutes": 2, "night_from": None, "night_to": None, "night_style": "black", "theme": "light",
}
TILE = {"name": "Kalender", "icon": "📅", "local_url": "https://kalender.local.example.org"}


def bearer(token):
    return {"Authorization": f"Bearer {token}"}


def run(s, cloudflare):
    """The whole session, the same calls in the same order for each backend."""
    call = s.call

    # Before anybody is logged in
    for path in ("/health", "/api/keys", "/.well-known/jwks.json", "/api/config", "/api/people/public", "/api/wall/config",
                 "/api/nothing", "/", "/api/people/public/", "/api/session", "/api//me"):
        call(f"first: {path}", "GET", path)
    for method, path in (("DELETE", "/api/me"), ("POST", "/api/session"), ("PUT", "/health"), ("OPTIONS", "/api/login"),
                         ("HEAD", "/api/config"), ("HEAD", "/health"), ("HEAD", "/api/wall/photos"), ("GET", "/api/login")):
        call(f"first: {method} {path}", method, path)
    for path in ("/openapi.json", "/docs", "/redoc"):
        call(f"first: {path}", "GET", path)

    # The people
    admin = s.login("login Admin", "Admin", ADMIN_PIN)
    call("me", "GET", "/api/me", who=admin)
    people = {}

    def add(name, step=None, **more):
        answer = call(step or f"add {name}", "POST", "/api/people", {"name": name, "pin": PIN} | more, who=admin)
        if s.status() == 201:
            people[name] = answer["id"]
        return answer

    add("Pat", role="PARENT", email="Pat@Example.org", color="#1199EE", language="en")
    add("Sam", role="PARENT", email="sam@example.org", language="de")
    add("Kim", email="kim@example.org")
    add("  Lou ", color=None, language=None, email=None)
    add("Noa", role="CHILD")
    add("Zoë Weiß")
    add("Łucja 🦄")
    add("李")
    for name in ("pat", "ZOË WEISS", " lou", "  LOU\u00a0", "łucja 🦄"):
        add(name, step=f"name taken {name!r}")
    add("Address taken", email="SAM@example.org")
    for name, body in {
        "nothing": {}, "no pin": {"name": "X"}, "long name": {"name": "x" * 51, "pin": PIN}, "no name": {"name": "", "pin": PIN},
        "null name": {"name": None, "pin": PIN}, "number as name": {"name": 5, "pin": PIN}, "short pin": {"name": "X", "pin": "123"},
        "long pin": {"name": "X", "pin": "12345"}, "pin with line end": {"name": "X", "pin": "1234\n"},
        "number as pin": {"name": "X", "pin": 1234}, "letters": {"name": "X", "pin": "12a4"}, "role": {"name": "X", "pin": PIN, "role": "BOSS"},
        "null role": {"name": "X", "pin": PIN, "role": None}, "colour": {"name": "X", "pin": PIN, "color": "red"},
        "colour with line end": {"name": "X", "pin": PIN, "color": "#112233\n"}, "language": {"name": "X", "pin": PIN, "language": "fr"},
        "address": {"name": "X", "pin": PIN, "email": "no address"}, "address without dot": {"name": "X", "pin": PIN, "email": "a@b"},
        "long address": {"name": "X", "pin": PIN, "email": "a" * 250 + "@b.ch"}, "list": [], "text": "x", "null": None,
    }.items():
        call(f"add refused: {name}", "POST", "/api/people", json.dumps(body).encode(), who=admin)
    add("X\ufffd")
    # All about a name that is taken: who takes the request answers 409, and nobody is added on one side only
    for name, raw, kind in (
        ("broken JSON", b'{"name": ', "application/json"), ("no body", None, None), ("empty body", b"", "application/json"),
        ("as a form", b"name=X&pin=1234", "application/x-www-form-urlencoded"), ("as text", b'{"name": "Pat", "pin": "2746"}', "text/plain"),
        ("no content type", b'{"name": "Pat", "pin": "2746"}', None), ("not UTF-8", b'{"name": "Pat\xff", "pin": "2746"}', "application/json"),
        ("with a charset", b'{"name": "Pat", "pin": "2746"}', "application/json; charset=utf-8"),
        ("two charsets", b'{"name": "Pat", "pin": "2746"}', "application/json; charset=utf-8; charset=us-ascii"),
        ("in UTF-16", '{"name": "Pat", "pin": "2746"}'.encode("utf-16"), "application/json"),
        ("with a byte order mark", b'\xef\xbb\xbf{"name": "Pat", "pin": "2746"}', "application/json"),
        ("a key twice", b'{"name": "First", "name": "Pat", "pin": "2746"}', "application/json"),
        ("key in other letters", b'{"Name": "Pat", "pin": "2746"}', "application/json"),
        ("half a character", b'{"name": "X\\ud800", "pin": "2746"}', "application/json"),
        ("two megabytes", json.dumps({"name": "Pat", "pin": PIN, "more": "x" * 2_000_000}).encode(), "application/json"),
        ("text after it", b'{"name": "X", "pin": "2746"} {}', "application/json"),
    ):
        call(f"add: {name}", "POST", "/api/people", raw, who=admin, content_type=kind)
    add("x" * 50)
    add("🦄" * 50)
    add("Extra", unknown=1, id=99)
    add("   ", step="add spaces")
    add("Null\u0000char", step="add a null character")
    add("Pat", step="add: other scripts' digits", pin="١٢٣٤")

    # Addresses count once the mailed link was opened
    pat_link, sam_link, kim_link = (s.link("confirm-email") for _ in range(3))
    call("people before confirming", "GET", "/api/people", who=admin)
    call("not confirmed outside", "GET", "/api/me", headers=cloudflare.headers("pat@example.org"))
    for step, body, headers in (
        ("outside", {"token": pat_link}, TUNNEL), ("unknown", {"token": "x"}, {}), ("empty", {"token": ""}, {}),
        ("long", {"token": "x" * 101}, {}), ("nothing", {}, {}), ("Pat", {"token": pat_link}, {}), ("Pat again", {"token": pat_link}, {}),
        ("Sam", {"token": sam_link}, {}),
    ):
        call(f"confirm address: {step}", "POST", "/api/email-confirm", body, headers=headers)
    # Taken meanwhile by somebody else who confirmed it first
    add("Robin", email="kim@example.org")
    call("confirm address: Robin, as Kim's", "POST", "/api/email-confirm", {"token": s.link("confirm-email")})
    call("confirm address: taken", "POST", "/api/email-confirm", {"token": kim_link})
    call("Robin without address", "PATCH", f"/api/people/{people['Robin']}", {"email": None}, who=admin)
    call("Kim's address again", "PATCH", f"/api/people/{people['Kim']}", {"email": "Kim@example.org"}, who=admin)
    call("confirm address: Kim", "POST", "/api/email-confirm", {"token": s.link("confirm-email")})

    # Logins
    pat, sam = s.login("login Pat", "Pat"), s.login("login Sam in other letters", "  sAM ")
    kim, lou = s.login("login Kim", "Kim"), s.login("login Lou", "lou")
    s.login("login Zoë Weiß as WEISS", "zoë weiss")
    s.login("login again at the same browser", "Pat", who=pat)
    second = s.login("login Kim at Pat's browser", "Kim", who=pat.copy())
    call("me at Pat's browser", "GET", "/api/me", who=second)
    s.login("login outside", "Pat", headers=TUNNEL)
    s.login("login without the app header", "Pat", app=False)
    s.login("login with another app header", "Pat", app=False, headers={"X-Requested-With": "XMLHttpRequest"})
    s.login("login unknown", "Nobody")
    s.login("login wrong PIN", "Noa", WRONG_PIN)
    s.login("login no PIN", "Noa", "")
    s.login("login with an empty device", "Noa", who=Browser(hub_device=""))
    s.login("login with a device of one's own", "Noa", who=Browser(hub_device="chosen-by-me"))
    for name, browser in (("Pat", pat), ("Sam", sam), ("Kim", kim), ("Lou", lou)):
        call(f"me as {name}", "GET", "/api/me", who=browser)

    browsers = matrix(s, cloudflare, people, {"Pat": pat, "Sam": sam, "Kim": kim})
    pat, sam, kim = browsers["Pat"], browsers["Sam"], browsers["Kim"]

    # One's own account
    for step, body in {
        "language": {"language": "de"}, "same language": {"language": "de"}, "no language": {"language": None}, "theme": {"theme": "pastel"},
        "colour": {"color": "#Aa00fF"}, "nothing": {}, "no theme, no colour": {"theme": None, "color": None}, "theme again": {"theme": "light"},
        "bad theme": {"theme": "neon"}, "bad language": {"language": "DE"}, "bad colour": {"color": "#12345"}, "unknown key": {"role": "PARENT"},
    }.items():
        call(f"change me: {step}", "PATCH", "/api/me", body, who=kim)
    call("change me outside", "PATCH", "/api/me", {"language": "de", "color": "#00aa00"}, headers=cloudflare.headers("kim@example.org"))
    for step, old, new in (("wrong", WRONG_PIN, NEW_PIN), ("bad", PIN, "12"), ("ok", PIN, NEW_PIN), ("back", NEW_PIN, PIN)):
        call(f"own PIN: {step}", "PUT", "/api/me/pin", {"old_pin": old, "pin": new}, who=kim)
    call("me after the new PIN", "GET", "/api/me", who=kim)
    call("other browser after the new PIN", "GET", "/api/me", who=second)

    # Renewing: the same login, a day, three weeks and almost a month old; only by the hub's own page
    for step, left in (("fresh", 30 * DAY - 3600), ("two days old", 28 * DAY), ("last week", 3 * DAY), ("expired", -60), ("expired just now", -1)):
        old = s.aged(pat, left)
        call(f"session of a login {step}", "GET", "/api/session", headers=bearer(old.token))
        call(f"me with a login {step}", "GET", "/api/me", who=old.copy())
        call(f"me with a login {step}, no manage cookie", "GET", "/api/me", who=old.without("hub_manage"))
        call(f"people with a login {step}", "GET", "/api/people", who=old.copy())
    odd = s.aged(pat, 3 * DAY)
    odd.cookies["hub_manage"] = s.aged(sam, 3 * DAY).cookies["hub_manage"]
    call("me with another's manage cookie", "GET", "/api/me", who=odd.copy())
    call("people with another's manage cookie", "GET", "/api/people", who=odd.copy())

    # Tokens nobody should accept
    stranger = ed25519.Ed25519PrivateKey.generate()
    good = claims_of(pat.token)
    kid = jwt.get_unverified_header(pat.token)["kid"]
    none = ".".join(base64.urlsafe_b64encode(json.dumps(p).encode()).rstrip(b"=").decode() for p in ({"alg": "none", "typ": "JWT"}, good)) + "."
    for step, token in {
        "another key": jwt.encode(good, stranger, "EdDSA", {"kid": kid}), "no signature": none,
        "HS256 with the public key": jwt.encode(good, "x" * 32, "HS256", {"kid": kid}),
        "manage as session": pat.cookies["hub_manage"], "another issuer": s.aged(pat, DAY, iss="other").token,
        "older version": s.aged(pat, DAY, ver=good["ver"] - 1).token, "no such person": s.aged(pat, DAY, sub="9999").token,
        "person no number": s.aged(pat, DAY, sub="x").token, "no jti": s.aged(pat, DAY, jti=None).token,
        "version as text": s.aged(pat, 30 * DAY - 3600, ver=str(good["ver"])).token, "no kind": s.aged(pat, DAY, typ=None).token,
        "other kid": jwt.encode(good, s.key(), "EdDSA", {"kid": "other"}), "no kid": jwt.encode(good, s.key(), "EdDSA"),
        "garbage": "x.y.z", "cut": pat.token[:-4], "empty": "",
    }.items():
        call(f"token: {step}, as cookie", "GET", "/api/me", who=Browser(hub_session=token))
        call(f"token: {step}, as app", "GET", "/api/session", headers=bearer(token))
    for step, headers in {
        "first good, second bad": [("Cookie", f"hub_session={pat.token}; hub_session=x")],
        "first bad, second good": [("Cookie", f"hub_session=x; hub_session={pat.token}")],
        "in two headers": [("Cookie", "hub_session=x"), ("Cookie", f"hub_session={pat.token}")],
        "in quotes": [("Cookie", f'hub_session="{pat.token}"')],
        "basic": [("Authorization", "Basic eDp5")], "bearer in small letters": [("Authorization", f"bearer {pat.token}")],
        "bearer alone": [("Authorization", "Bearer")], "bearer wins over the cookie": [("Authorization", "Bearer x"), ("Cookie", f"hub_session={pat.token}")],
        "basic beside the cookie": [("Authorization", "Basic eDp5"), ("Cookie", f"hub_session={pat.token}")],
    }.items():
        call(f"two ways: {step}", "GET", "/api/session", headers=headers)

    tiles(s, cloudflare, people, pat, sam, kim, lou)
    gate(s, cloudflare, pat, sam, kim)
    managing(s, people, admin, pat, sam, kim)
    pins_and_locks(s, people, pat, sam)
    wall(s, pat)

    # Logging out
    here, there = s.login("login Kim here", "Kim"), s.login("login Kim there", "Kim")
    token = here.token
    call("logout", "POST", "/api/logout", who=here)
    call("me after logout", "GET", "/api/me", who=Browser(hub_session=token))
    call("session after logout", "GET", "/api/session?app=budget", headers=bearer(token))
    call("logout again", "POST", "/api/logout", who=Browser(hub_session=token))
    call("the other login", "GET", "/api/me", who=there)
    renewed = s.aged(there, 3 * DAY)
    call("renewed before logout", "GET", "/api/me", who=renewed)
    call("logout of the older copy", "POST", "/api/logout", who=s.aged(there, 10 * DAY))
    call("the renewed copy", "GET", "/api/me", who=renewed)
    again, also = s.login("login Kim again", "Kim"), s.login("login Kim also", "Kim")
    call("logout everywhere", "POST", "/api/logout-everywhere", who=again.copy())
    call("the other after it", "GET", "/api/me", who=also)
    call("logout everywhere, nobody", "POST", "/api/logout-everywhere", who=also)

    leave_for_swapped(s, people)


def matrix(s, cloudflare, people, browsers):
    """Every route as every visitor: changes once with a body that is refused (who hears what before that) and once with
    a good one."""
    call = s.call
    child = people["Noa"]
    tile = call("matrix: a tile", "POST", "/api/tiles", TILE | {"app_key": "budget", "people": list(people.values())[:4]},
                who=browsers["Pat"])["id"]
    for name in ("Pat", "Kim"):
        call(f"matrix: {name} uses it", "GET", "/api/session?app=budget", headers=bearer(browsers[name].token))
    routes = [
        ("GET", "/health", None), ("GET", "/api/keys", None), ("GET", "/.well-known/jwks.json", None), ("GET", "/api/config", None),
        ("GET", "/api/people/public", None), ("GET", "/api/me", None), ("GET", "/api/people", None), ("GET", "/api/tiles", None),
        ("GET", "/api/tiles/manage", None), ("GET", "/api/session", None), ("GET", "/api/session?app=budget", None),
        ("GET", "/api/session?app=nothing", None), ("GET", "/api/session?app=", None), ("GET", "/api/apps/budget/people", None),
        ("GET", "/api/apps/nothing/people", None), ("GET", "/api/apps/budget/forward-auth", None),
        ("GET", "/api/apps/nothing/forward-auth", None), ("GET", "/api/wall/settings", None), ("GET", "/api/wall/config", None),
        ("GET", "/api/wall/weather", None), ("GET", "/api/wall/events", None), ("GET", "/api/wall/photos", None),
        ("GET", f"/api/wall/photos/{photo_id(PHOTOS['small'])}", None), ("GET", "/api/wall/photos/0123456789abcdef", None),
        ("POST", "/api/login", {"name": "Kim", "pin": PIN}), ("PATCH", "/api/me", {"color": "#00aa11"}),
        ("PUT", "/api/me/pin", {"old_pin": WRONG_PIN, "pin": NEW_PIN}), ("POST", "/api/pin-reset", {"name": "Nobody"}),
        ("POST", "/api/pin-reset/confirm", {"token": "x", "pin": PIN}), ("POST", "/api/email-confirm", {"token": "x"}),
        ("POST", "/api/people", {"name": "Once", "pin": PIN}), ("PATCH", f"/api/people/{child}", {"color": "#334455"}),
        ("PATCH", f"/api/people/{people['Sam']}", {"color": "#334455"}), ("PUT", f"/api/people/{child}/pin", {"pin": PIN}),
        ("PUT", f"/api/people/{people['Pat']}/pin", {"pin": PIN}), ("DELETE", f"/api/people/{child}", None),
        ("DELETE", "/api/people/9999", None), ("POST", "/api/tiles", TILE), ("PATCH", f"/api/tiles/{tile}", {"icon": "🗓️"}),
        ("PATCH", "/api/tiles/9999", {"icon": "x"}), ("DELETE", f"/api/tiles/{tile}", None), ("DELETE", "/api/tiles/9999", None),
        ("PUT", "/api/tiles/order", [tile]), ("PUT", "/api/wall/settings", WALL),
        ("POST", "/api/logout", None), ("POST", "/api/logout-everywhere", None),
    ]
    visitors = ("nobody", "Pat", "Sam", "Kim", "app at home as Pat", "Pat without manage cookie", "Pat without app header",
                "nobody outside", "Pat's cookies outside", "app outside with Pat's hub login", "Pat outside", "Kim outside", "stranger outside",
                "Cloudflare login at home")
    for method, path, body in routes:
        # Logging out ends the login that all others use: each visitor gets one of their own
        if path.startswith("/api/logout"):
            browsers = {name: s.login(f"{path}: login {name}", name) for name in browsers}
        for visitor in visitors:
            who, headers, app = None, {}, visitor != "Pat without app header"
            match visitor:
                case "Pat" | "Sam" | "Kim":
                    who = browsers[visitor].copy()
                case "app at home as Pat":
                    headers = bearer(browsers["Pat"].token)
                case "Pat without manage cookie":
                    who = browsers["Pat"].without("hub_manage", "hub_device")
                case "Pat without app header":
                    who = browsers["Pat"].copy()
                case "nobody outside":
                    headers = TUNNEL
                case "Pat's cookies outside":
                    who, headers = browsers["Pat"].copy(), TUNNEL
                case "app outside with Pat's hub login":
                    headers = TUNNEL | bearer(browsers["Pat"].token)
                case "Pat outside" | "Kim outside" | "stranger outside":
                    headers = cloudflare.headers(f"{visitor.split()[0].lower()}@example.org")
                case "Cloudflare login at home":
                    headers = {"Cf-Access-Jwt-Assertion": cloudflare.token("pat@example.org")}
            if method == "GET" and not app:
                continue
            if body is not None:
                call(f"{method} {path} as {visitor}, bad body", method, path, {"x": PIN}, who=who and who.copy(), headers=headers, app=app)
            call(f"{method} {path} as {visitor}", method, path, body, who=who, headers=headers, app=app)
            if path == "/api/logout-everywhere" and visitor in browsers:
                browsers[visitor] = s.login(f"{path}: login {visitor} again", visitor)
    for name, browser in browsers.items():
        s.login(f"after the matrix: {name}", name, who=browser)
    return browsers


def tiles(s, cloudflare, people, pat, sam, kim, lou):
    call = s.call
    for browser, name in ((pat, "Pat"), (sam, "Sam"), (kim, "Kim"), (lou, "Lou")):
        s.login(f"tiles: login {name}", name, who=browser)
    for step, change in {
        "all": {"name": "Chat", "app_key": "chat", "people": [people["Pat"], people["Kim"], people["Zoë Weiß"], people["Łucja 🦄"], people["李"]],
                "share_email": True, "cf_audience": CHAT_AUDIENCE, "local_url": "https://chat.local.example.org/start?x=1", "remote_url": "https://chat.example.org"},
        "key taken": {"app_key": "chat"}, "person twice": {"app_key": "twice", "people": [people["Kim"], people["Kim"]]},
        "unknown person": {"people": [9999]}, "http on this machine": {"local_url": "http://localhost:5173/x"},
        "http": {"local_url": "http://kalender.local.example.org"}, "no address": {"local_url": None}, "script": {"local_url": "javascript:alert(1)"},
        "space in address": {"local_url": "https://a b"}, "address with line end": {"local_url": "https://a.example.org\n"},
        "long address": {"local_url": "https://" + "a" * 293}, "empty outside address": {"remote_url": ""}, "key in capitals": {"app_key": "Budget"},
        "short key": {"app_key": "a"}, "long key": {"app_key": "a" * 21}, "empty key": {"app_key": ""}, "icon null": {"icon": None},
        "long icon": {"icon": "x" * 17}, "sixteen unicorns": {"icon": "🦄" * 16}, "audience": {"cf_audience": "A" * 64}, "people null": {"people": None},
        "people as text": {"people": "x"}, "position": {"position": 77}, "share null": {"share_email": None},
    }.items():
        answer = call(f"add tile: {step}", "POST", "/api/tiles", TILE | change, who=pat)
        if step == "all":
            chat = answer["id"]
    # With a key that is taken: who takes the request answers 409, and no tile is added on one side only
    for step, change in {
        "numbers as text": {"people": [str(people["Kim"])]}, "numbers with .0": {"people": [float(people["Kim"])]},
        "share as text": {"share_email": "true"}, "share as number": {"share_email": 1},
    }.items():
        call(f"add tile: {step}", "POST", "/api/tiles", TILE | {"app_key": "chat"} | change, who=pat)
    manage = call("tiles to manage", "GET", "/api/tiles/manage", who=pat)
    budget = next(t["id"] for t in manage if t["app_key"] == "budget")
    call("Sam uses the budget", "GET", "/api/apps/budget/people", headers=bearer(sam.token))
    call("change tile: Sam is in use", "PATCH", f"/api/tiles/{budget}", {"people": [people["Pat"]]}, who=pat)
    call("change tile: key in use", "PATCH", f"/api/tiles/{budget}", {"app_key": "budget2"}, who=pat)
    call("change tile: key away in use", "PATCH", f"/api/tiles/{budget}", {"app_key": None}, who=pat)
    call("delete tile: in use", "DELETE", f"/api/tiles/{budget}", who=pat)
    for step, body in {
        "name": {"name": " Kasse "}, "name null": {"name": None}, "empty name": {"name": ""}, "outside": {"remote_url": "https://budget.example.org"},
        "outside away": {"remote_url": None}, "same key": {"app_key": "budget"}, "key taken": {"app_key": "chat"}, "people null": {"people": None},
        "unknown person": {"people": [people["Pat"], people["Sam"], people["Kim"], 9999]}, "share": {"share_email": True}, "share null": {"share_email": None},
        "nothing": {}, "Kim away": {"people": [people["Sam"], people["Pat"]]}, "Kim back": {"people": [people["Kim"], people["Pat"], people["Sam"]]},
        "bad url": {"local_url": "ftp://x"}, "http url": {"local_url": "http://127.0.0.1:8000"}, "url back": {"local_url": TILE["local_url"]},
    }.items():
        call(f"change tile: {step}", "PATCH", f"/api/tiles/{budget}", body, who=pat)
    call("the chat's key used by Pat", "GET", "/api/session?app=chat", headers=bearer(pat.token))
    call("change tile: one's own use protects nothing", "PATCH", f"/api/tiles/{chat}", {"app_key": "chat2"}, who=pat)
    call("change tile: chat's key back", "PATCH", f"/api/tiles/{chat}", {"app_key": "chat"}, who=pat)
    ids = [t["id"] for t in manage]
    for step, order in (("reversed", ids[::-1]), ("one missing", ids[1:]), ("one twice", ids + ids[:1]), ("unknown", ids[1:] + [9999]), ("no list", {}), ("texts", ["a"])):
        call(f"order: {step}", "PUT", "/api/tiles/order", order, who=sam)
    for path in ("/api/tiles/abc", "/api/tiles/0", "/api/tiles/-1", "/api/tiles/99999999999999999999", "/api/tiles/1.5"):
        call(f"delete {path}", "DELETE", path, who=sam)
    # One that nobody uses goes, with its people's access
    unused = call("add tile: unused", "POST", "/api/tiles", TILE | {"app_key": "unused", "people": [people["Pat"], people["Kim"]]}, who=pat)["id"]
    call("delete tile: unused", "DELETE", f"/api/tiles/{unused}", who=pat)
    call("delete tile: gone", "DELETE", f"/api/tiles/{unused}", who=pat)
    for name, browser in (("Pat", pat), ("Sam", sam), ("Kim", kim), ("Lou", lou)):
        call(f"tiles as {name}", "GET", "/api/tiles", who=browser)
    for name in ("pat", "kim"):
        call(f"tiles as {name} outside", "GET", "/api/tiles", headers=cloudflare.headers(f"{name}@example.org"))

    # The apps: their people, addresses only where the tile shares them, and each app's own Cloudflare application
    for key in ("budget", "chat", "BUDGET", "chat%20", "ch%2Fat"):
        call(f"people of {key}", "GET", f"/api/apps/{key}/people", headers=bearer(kim.token))
        call(f"session for {key}", "GET", f"/api/session?app={key}", headers=bearer(kim.token))
    call("session, app twice", "GET", "/api/session?app=chat&app=budget", headers=bearer(lou.token))
    call("no access to the app", "GET", "/api/apps/chat/people", headers=bearer(lou.token))
    other = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    for step, more in {
        "for the hub": {}, "for the chat": {"aud": [CHAT_AUDIENCE]}, "for both": {"aud": ["x", CHAT_AUDIENCE, AUDIENCE]}, "aud as text": {"aud": AUDIENCE},
        "for another": {"aud": ["x"]}, "expired": {"exp": int(time.time()) - 60}, "another team": {"iss": "https://other.example.org"},
        "issuer with slash": {"iss": f"https://{TEAM}/"}, "no exp": {"drop": ["exp"]}, "no aud": {"drop": ["aud"]}, "no iss": {"drop": ["iss"]}, "no email": {"drop": ["email"]},
        "from the future": {"iat": int(time.time()) + 600}, "not yet": {"nbf": int(time.time()) + 600}, "no iat": {"drop": ["iat"]},
        "another key": {"key": other}, "unknown kid": {"kid": "other"}, "no kid": {"kid": None}, "HS256": {"key": "x" * 32, "algorithm": "HS256"},
        "RS512": {"algorithm": "RS512"}, "address in capitals": {"email": " KIM@Example.ORG "}, "address null": {"email": None}, "address a number": {"email": 5},
    }.items():
        headers = cloudflare.headers(**({"email": "kim@example.org"} | more))
        for path in ("/api/me", "/api/session?app=chat", "/api/session?app=budget", "/api/apps/chat/people", "/api/apps/chat/forward-auth"):
            call(f"Cloudflare token {step}: {path}", "GET", path, headers=headers)


def gate(s, cloudflare, pat, sam, kim):
    call = s.call
    path, page = "/api/apps/chat/forward-auth", {"Accept": "text/html,*/*", "X-Forwarded-Method": "GET"}
    unicorn, weiss, li = (s.login(f"gate: login {n}", n) for n in ("Łucja 🦄", "Zoë Weiß", "李"))
    for name, browser in (("nobody", None), ("Pat", pat), ("Kim", kim), ("Łucja", unicorn), ("Zoë", weiss), ("李", li), ("Sam, no access", sam),
                          ("Pat in the last week", s.aged(pat, 3 * DAY)), ("Pat, renewal tried", s.aged(pat, 3 * DAY)), ("Pat, expired", s.aged(pat, -60))):
        if "tried" in name:
            browser.cookies["hub_renew_tried"] = "1"
        for step, headers in {
            "a page": page | {"X-Forwarded-Uri": "/c/1?q=a b&x=ü".encode()}, "a page, no address": page, "no page": {"Accept": "*/*", "X-Forwarded-Uri": "/x"},
            "another site": page | {"X-Forwarded-Uri": "//evil.example.org/x"}, "a whole address": page | {"X-Forwarded-Uri": "https://evil.example.org/"},
            "a change": page | {"X-Forwarded-Method": "POST"}, "a socket": page | {"Upgrade": "websocket"}, "no method": {"Accept": "text/html"},
            "its own login": bearer("the-app's-own") | {"X-Forwarded-Uri": "/api"}, "a page outside": page | TUNNEL,
            "through Cloudflare": page | cloudflare.headers("pat@example.org", aud=[CHAT_AUDIENCE]),
        }.items():
            call(f"gate: {name}, {step}", "GET", path, who=browser.copy() if browser else None, headers=headers)
    call("gate: a hub login as Bearer", "GET", path, headers=bearer(pat.token))
    call("gate: unknown app", "GET", "/api/apps/nothing/forward-auth", who=pat.copy(), headers=page)
    call("gate: HEAD", "HEAD", path, who=pat.copy())
    call("gate: POST", "POST", path, who=pat.copy())


def managing(s, people, admin, pat, sam, kim):
    """People's details, by whom, and leaving."""
    call = s.call
    s.login("managing: login Pat", "Pat", who=pat)
    s.login("managing: login Admin", "Admin", ADMIN_PIN, who=admin)

    def change(step, name, body, who=pat):
        return call(f"change {name}: {step}", "PATCH", f"/api/people/{people.get(name, name)}", body, who=who)

    for step, body in {
        "name": {"name": " Noah "}, "other letters": {"name": "NOAH"}, "name back": {"name": "Noa"}, "name taken": {"name": "kim"}, "name null": {"name": None}, "empty name": {"name": ""},
        "colour": {"color": "#abcdef"}, "colour null": {"color": None}, "language": {"language": "en"}, "language null": {"language": None},
        "role null": {"role": None}, "active null": {"active": None}, "unknown key": {"theme": "light"}, "nothing": {}, "address": {"email": "noa@example.org"},
        "same address waiting": {"email": "NOA@example.org"}, "address taken": {"email": "kim@example.org"}, "another address": {"email": "noa2@example.org"},
        "address away": {"email": None}, "parent": {"role": "PARENT"}, "active as text": {"active": "true"}, "active as number": {"active": 1}, "pin": {"pin": PIN},
    }.items():
        change(step, "Noa", body)
    noa_links = [s.link("confirm-email") for _ in range(2)]
    call("the replaced address's link", "POST", "/api/email-confirm", {"token": noa_links[0]})
    call("the removed address's link", "POST", "/api/email-confirm", {"token": noa_links[1]})
    change("now another parent", "Noa", {"name": "X"})
    call("PIN of another parent", "PUT", f"/api/people/{people['Noa']}/pin", {"pin": PIN}, who=pat)
    call("delete another parent", "DELETE", f"/api/people/{people['Noa']}", who=pat)
    change("own address without PIN", "Pat", {"email": "pat2@example.org"})
    change("own address, wrong PIN", "Pat", {"email": "pat2@example.org", "current_pin": WRONG_PIN})
    change("own address", "Pat", {"email": "pat2@example.org", "current_pin": PIN})
    change("own address as it is", "Pat", {"email": "pat@example.org"})
    call("the link to the address given up", "POST", "/api/email-confirm", {"token": s.link("confirm-email")})
    change("same address, other name", "Pat", {"name": "Pat", "email": "pat@example.org"})
    call("own PIN as a parent", "PUT", f"/api/people/{people['Pat']}/pin", {"pin": NEW_PIN}, who=pat)
    call("people as Pat", "GET", "/api/people", who=pat)
    call("people as Noa", "GET", "/api/people", who=s.login("login Noa", "Noa"))
    # More mails in an hour than are sent
    for i in range(5):
        change(f"address {i}", "  Lou ", {"email": f"lou{i}@example.org"})
    for path in ("abc", "9999", "0", "99999999999999999999", "1.0", "%201"):
        change("no such person", path, {"color": None})

    # Leaving: only once inactive; the last parent stays
    robin = s.login("login Robin", "Robin")
    call("delete: active", "DELETE", f"/api/people/{people['Robin']}", who=pat)
    change("inactive", "Robin", {"active": False})
    call("inactive: me", "GET", "/api/me", who=robin)
    call("inactive: session", "GET", "/api/session", headers=bearer(robin.token))
    s.login("inactive: login", "Robin")
    change("active again", "Robin", {"active": True})
    call("active again: the old login", "GET", "/api/me", who=robin)
    change("inactive again", "Robin", {"active": False})
    call("public people without Robin", "GET", "/api/people/public")
    call("delete", "DELETE", f"/api/people/{people['Robin']}", who=pat)
    call("delete again", "DELETE", f"/api/people/{people['Robin']}", who=pat)
    call("the name is free", "POST", "/api/people", {"name": "Robin", "pin": PIN}, who=pat)
    noa = s.login("login Noa as a parent", "Noa")
    change("no parent any more", "Noa", {"role": "CHILD"}, who=noa)
    sam_leaves = s.login("login Sam, who leaves", "Sam")
    change("inactive by themselves", "Sam", {"active": False}, who=sam_leaves)
    call("Sam's login after it", "GET", "/api/people", who=sam_leaves)
    call("Sam outside after it", "GET", "/api/me", headers=Cloudflare(s.state).headers("sam@example.org"))
    change("Admin a child", "1", {"role": "CHILD"}, who=admin)
    change("the last parent a child", "Pat", {"role": "CHILD"})
    change("the last parent inactive", "Pat", {"active": False})
    change("the last parent, as it is", "Pat", {"role": "PARENT", "active": True})
    change("Sam back, by another", "Sam", {"active": True})


def pins_and_locks(s, people, pat, sam):
    call = s.call
    # A forgotten PIN
    s.mails_read = len(settled(s))
    for step, name in (("Kim", " KIM "), ("no address", "Noa"), ("unknown", "Nobody"), ("inactive", "Sam")):
        call(f"forgot: {step}", "POST", "/api/pin-reset", {"name": name})
    first = s.link("reset-pin")
    call("forgot: Kim again", "POST", "/api/pin-reset", {"name": "Kim"})
    second = s.link("reset-pin")
    old = s.login("login Kim before the reset", "Kim")
    for step, body, headers in (
        ("outside", {"token": second, "pin": NEW_PIN}, TUNNEL), ("bad PIN", {"token": second, "pin": "1"}, {}), ("as an address", None, {}),
        ("ok", {"token": second, "pin": NEW_PIN}, {}), ("again", {"token": second, "pin": NEW_PIN}, {}), ("the older link", {"token": first, "pin": NEW_PIN}, {}),
    ):
        if body is None:
            call("reset link: as an address link", "POST", "/api/email-confirm", {"token": first})
        else:
            call(f"reset link: {step}", "POST", "/api/pin-reset/confirm", body, headers=headers)
    call("the login from before the reset", "GET", "/api/me", who=old)
    s.login("login Kim, old PIN", "Kim")
    s.login("login Kim, new PIN", "Kim", NEW_PIN)
    for i in range(3):
        call(f"forgot: Kim, number {i + 3}", "POST", "/api/pin-reset", {"name": "Kim"})
    call("Kim's PIN by a parent", "PUT", f"/api/people/{people['Kim']}/pin", {"pin": PIN}, who=pat)

    # Locks: the first 15 minutes, the known browser isn't locked and counts by itself
    known = s.login("lock: Zoë's browser", "Zoë Weiß")
    for i in range(6):
        s.login(f"lock: wrong {i + 1}", "Zoë Weiß", WRONG_PIN)
    s.login("lock: right PIN", "Zoë Weiß")
    call("lock: the login goes on", "GET", "/api/me", who=known)
    for i in range(6):
        s.login(f"lock: wrong {i + 1} at the known browser", "Zoë Weiß", WRONG_PIN, who=known.copy())
    s.login("lock: right PIN, browser forgotten", "Zoë Weiß", who=known.copy())
    call("lock: a parent sets a new PIN", "PUT", f"/api/people/{people['Zoë Weiß']}/pin", {"pin": PIN}, who=pat)
    s.login("lock: gone", "Zoë Weiß")
    # One's own PIN counts as well
    kim = s.login("lock: login Kim", "Kim")
    for i in range(6):
        call(f"lock: own PIN wrong {i + 1}", "PUT", "/api/me/pin", {"old_pin": WRONG_PIN, "pin": NEW_PIN}, who=kim)
    call("lock: Kim's lifted", "PUT", f"/api/people/{people['Kim']}/pin", {"pin": PIN}, who=pat)


def wall(s, pat):
    call = s.call
    call("wall: as saved", "GET", "/api/wall/settings", who=pat)
    for step, change in {
        "place": {"latitude": 47.3769, "longitude": 8.5417}, "half up": {"latitude": 47.125, "longitude": -8.675}, "half a place": {"latitude": 47.1},
        "place as numbers": {"latitude": 47, "longitude": 8}, "far": {"latitude": 91, "longitude": 8}, "night": {"night_from": "22:00", "night_to": "06:30"}, "half a night": {"night_to": "06:30"},
        "bad time": {"night_from": "24:00", "night_to": "06:30"}, "seconds": {"clock_seconds": 4}, "number as text": {"clock_seconds": "10"}, "number with .0": {"clock_seconds": 10.0},
        "number with .5": {"clock_seconds": 10.5}, "place as text": {"latitude": "47.1", "longitude": "8.5"}, "true as number": {"photos_per_round": True}, "style": {"night_style": "off"}, "theme null": {"theme": None}, "unknown key": {"x": 1},
        "the last": {"latitude": 47.3769, "longitude": 8.5417, "night_from": "21:15", "night_to": "06:30", "theme": "pastel"},
    }.items():
        call(f"wall: save {step}", "PUT", "/api/wall/settings", WALL | change, who=pat)
    call("wall: one key missing", "PUT", "/api/wall/settings", {k: v for k, v in WALL.items() if k != "latitude"}, who=pat)
    for path in ("config", "weather", "events", "photos"):
        call(f"wall: {path}", "GET", f"/api/wall/{path}")
        call(f"wall: {path} again", "GET", f"/api/wall/{path}")
        for host in ("evil.example.org", HOST.upper() + ":8086", "", "[::1]:80", HOST + "."):
            call(f"wall: {path} as {host!r}", "GET", f"/api/wall/{path}", headers={"Host": host})
    for name, relative in PHOTOS.items():
        call(f"photo: {name}", "GET", f"/api/wall/photos/{photo_id(relative)}")
        call(f"photo: {name} again", "GET", f"/api/wall/photos/{photo_id(relative)}")
    for path in ("..%2F..%2Fsigning-key.pem", "%00", "x" * 300, ""):
        call(f"photo: {path[:30]!r}", "GET", f"/api/wall/photos/{path}")
    small = f"/api/wall/photos/{photo_id(PHOTOS['small'])}"
    call("photo: part of it", "GET", small, headers={"Range": "bytes=0-99"})
    call("photo: HEAD", "HEAD", small)


def settled(s):
    """All mails, once no more come."""
    before = -1
    while len(s.mails()) != before:
        before = len(s.mails())
        time.sleep(1)
    return s.mails()


# --- comparing ---------------------------------------------------------------------------------------------------

SECRET = re.compile(r"^[\w-]{43}$")
UTC_SECONDS = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$")


class Normaliser:
    """Makes one backend's answers comparable with the other's."""

    def __init__(self, jwks, began):
        self.jwk, self.logins, self.revs, self.began = jwks["keys"][0], {}, set(), began

    def number(self, jti):
        if not isinstance(jti, str) or not re.fullmatch(r"[0-9a-f]{32}", jti):
            return f"odd: {jti!r}"
        return self.logins.setdefault(jti, f"<login {len(self.logins) + 1}>")

    def token(self, token, at):
        header = jwt.get_unverified_header(token)
        try:
            claims = jwt.decode(token, jwt.PyJWK(self.jwk).key, algorithms=["EdDSA"], options={"verify_exp": False})
        except jwt.PyJWTError as error:
            return f"not the hub's token: {error}"
        if header.get("kid") == self.jwk["kid"]:
            header["kid"] = "<the published key>"
        days, rest = divmod(claims["exp"] - at + 5, DAY)
        if isinstance(claims["exp"], int) and rest <= 10:
            claims["exp"] = f"<in {int(days)} days>"
        for name in ("jti", "sid"):
            if name in claims:
                claims[name] = self.number(claims[name])
        rev = claims["rev"]
        if re.fullmatch(r"[0-9a-f]{8}", rev):
            claims["rev"] = "<new>" if rev not in self.revs else "<as before>"
        return {"header": header, "claims": claims, "rev": rev}

    def cookie(self, line, at):
        first, *rest = [part.strip() for part in line.split(";")]
        name, value = first.split("=", 1)
        attributes = {}
        for part in rest:
            key, _, setting = part.partition("=")
            assert key.lower() not in attributes, line
            attributes[key.lower()] = setting.lower() if key.lower() == "samesite" else setting
        # Python says when it was cleared, Go 1970: both are over
        if attributes.get("max-age") == "0" and "expires" in attributes:
            when = datetime.strptime(attributes["expires"].replace("-", " "), "%a, %d %b %Y %H:%M:%S %Z").replace(tzinfo=timezone.utc)
            attributes["expires"] = "<over>" if when.timestamp() <= at + 1 else attributes["expires"]
        if value.startswith("eyJ"):
            value = self.token(value, at)
        elif SECRET.match(value):
            value = "<a secret>"
        elif value == '""':  # how Python writes an empty one
            value = ""
        return {"name": name, "value": value, "attributes": attributes}

    def value(self, value, at):
        if isinstance(value, dict):
            return {k: self.value(v, at) for k, v in value.items()}
        if isinstance(value, list):
            return [self.value(v, at) for v in value]
        if isinstance(value, str) and UTC_SECONDS.match(value):
            moment = datetime.fromisoformat(value).timestamp()
            return "<a time of this check>" if self.began - 1 <= moment <= at + 1 else value
        return value

    def record(self, record):
        out = {"status": record["status"], "headers": dict(record["headers"]), "cookies": [self.cookie(c, record["at"]) for c in record["cookies"]]}
        revs = {c["value"].pop("rev") for c in out["cookies"] if isinstance(c["value"], dict)}
        self.revs |= revs
        for name in ("etag", "last-modified"):  # each file was written by its own backend
            if name in out["headers"]:
                out["headers"][name] = "<present>"
        if record["method"] == "HEAD" and out["headers"].get("content-type") == "application/json":
            out["headers"].pop("content-length", None)  # of JSON, as in raw answers
        body = record.get("body")
        if "photo" in record:
            out["photo"] = record["photo"]
        elif record["status"] == 422:
            out["body"] = "<of a 422>"
            if not isinstance(body, dict) or not isinstance(body.get("detail"), list):  # the pages tell it by the list
                out["body"] = body
        elif record["path"] in ("/api/keys", "/.well-known/jwks.json") and record["status"] == 200:
            keys = [k | {name: "<the published key's>" for name in ("x", "kid") if k.get(name) == self.jwk[name]} for k in body["keys"]]
            out["body"] = body | {"keys": keys}
        elif record["path"] in ("/openapi.json", "/docs", "/redoc") and record["status"] == 200:
            out["headers"], out["body"] = {}, "<the API's document>"
        elif record["path"] == "/api/wall/photos" and record["status"] == 200:
            out["body"] = body | {"ids": sorted(body["ids"])}  # in random order
        else:
            out["body"] = self.value(body, record["at"])
        if record["step"] == "crossed: Noa, locked" and record["status"] == 429 and body["detail"]["minutes"] in range(1, 16):
            out["body"]["detail"]["minutes"] = "<up to 15>"  # this lock began before the swap
        return out


def normalised(records, earlier):
    """step -> its comparable answer. earlier: how many seconds before these requests the data's first time may be."""
    jwks = next(r for r in records if r["path"] == "/api/keys")["body"]
    kept, out = Normaliser(jwks, records[0]["at"] - earlier), {}
    for record in records:
        assert record["step"] not in out, f"two steps are called {record['step']}"
        out[record["step"]] = kept.record(record)
    return out


NOTHING = "<nothing>"


def differences(a, b, path=""):
    """(path, Python's, Go's) wherever a and b differ; a photo's size may differ by 1 px, its colours a little."""
    if isinstance(a, dict) and isinstance(b, dict):
        return [d for key in sorted(set(a) | set(b)) for d in differences(a.get(key, NOTHING), b.get(key, NOTHING), f"{path}/{key}")]
    if isinstance(a, list) and isinstance(b, list) and len(a) == len(b):
        return [d for i, (x, y) in enumerate(zip(a, b)) for d in differences(x, y, f"{path}/{i}")]
    tolerance = 1 if path.startswith("/photo/size/") else 12 if path.startswith("/photo/corners/") else 0
    if type(a) is type(b) and (a == b or tolerance and abs(a - b) <= tolerance):  # 0 is not False, 1 not 1.0
        return []
    return [(path, a, b)]


def bad_422s(records):
    """Where a 422's detail is no list, or repeats what was sent: texts of three letters or more, numbers of three digits."""
    found = []
    for record in records:
        if record["status"] == 422:
            body = record.get("body")  # none at all is a fault too
            if not isinstance(body, dict) or not isinstance(body.get("detail"), list):
                found.append(f"{record['step']}: its detail is no list")
            sent = re.findall(r'"([^"]{3,})"(?!\s*:)', record["sent"]) + re.findall(r"\d{3,}", record["sent"])  # values, not keys
            for value in sent:
                if re.search(rf"(?<!\w){re.escape(value)}(?!\w)", record["answer"]):
                    found.append(f"{record['step']}: repeats {value!r}")
    return found


# --- the differences there are -----------------------------------------------------------------------------------------


def answers(python, go, status=None):
    """The paths at which two whole bodies and statuses differ."""
    return {"/status": status, "/body": (python, go)} if status else {"/body": (python, go)}


def detail(code):
    return {"detail": code}


def paths_of(python, go):
    return {path: (a, b) for path, a, b in differences(python, go)}


INVALID = "<of a 422>"
BROKEN_500 = {
    "/headers/content-type": ("text/plain; charset=utf-8", "application/json"), "/headers/content-length": ("21", NOTHING),
    "/body": ("Internal Server Error", detail("unexpected error occurred")),
}
TOO_LARGE = BROKEN_500 | {"/status": (500, 422), "/body": ("Internal Server Error", INVALID)}
PHOTO_HEADERS = {"/headers/accept-ranges": ("bytes", NOTHING), "/headers/etag": ("<present>", NOTHING), "/headers/last-modified": ("<present>", NOTHING)}
SLASH = {"/status": (307, 404), "/body": ("", detail("Not Found")), "/headers/content-length": ("0", NOTHING), "/headers/content-type": (NOTHING, "application/json")}
SMALL = f"GET /api/wall/photos/{photo_id(PHOTOS['small'])} as "
AT_HOME = ("nobody", "Pat", "Sam", "Kim", "app at home as Pat", "Pat without manage cookie", "Cloudflare login at home")
SEEN = [[200, 30, 30], [30, 160, 60], [31, 60, 200], [220, 200, 41]]


def twice(name, paths):
    return {f"photo: {name}": paths, f"photo: {name} again": paths}


def corners(python, go):
    return paths_of({"photo": {"corners": python}}, {"photo": {"corners": go}})


# Differences on purpose: reason -> {step: {path: (Python's, Go's)}}. A step has exactly those its reasons name, and
# everything else is equal.
ALLOWED = {
    "a path with a trailing slash is a 404, not sent on (accepted)": {
        "first: /api/people/public/": SLASH | {"/headers/location": (f"http://{HOST}/api/people/public", NOTHING)},
        "photo: ''": SLASH | {"/headers/location": (f"http://{HOST}/api/wall/photos", NOTHING)},
    },
    "the API's document isn't published (spec)": {
        f"first: {path}": answers("<the API's document>", detail("Not Found"), (200, 404)) | {"/headers/content-type": (NOTHING, "application/json")}
        for path in ("/openapi.json", "/docs", "/redoc")
    },
    "a PIN is the digits 0 to 9, not other scripts' (spec)": {"add: other scripts' digits": answers(detail("name_taken"), INVALID, (409, 422))},
    "numbers and true or false are JSON's, not texts, and not each other (accepted)": {
        f"add tile: {step}": answers(detail("app_key_taken"), INVALID, (409, 422)) for step in ("numbers as text", "share as text", "share as number")
    } | {
        f"change Noa: active as {step}": answers(detail("other_parent"), INVALID, (403, 422)) for step in ("text", "number")
    } | {
        "wall: save number as text": answers(WALL, INVALID, (200, 422)),
        "wall: save place as text": answers(WALL | {"latitude": 47.1, "longitude": 8.5}, INVALID, (200, 422)),
        "wall: save true as number": answers(WALL | {"photos_per_round": 1}, INVALID, (200, 422)),
    },
    "transparent parts of a photo are white, not black (spec)": twice("transparent", corners(SEEN, [[255, 255, 255]] * 4)),
    "a photo of another format that is only named .jpg isn't shown (accepted)": twice("gif named jpg", {
        "/status": (200, 404), "/body": (NOTHING, detail("photo_not_found")), "/headers/cache-control": ("public, max-age=86400", NOTHING),
        "/headers/content-length": (True, NOTHING), "/headers/content-type": ("image/jpeg", "application/json"),
        "/photo": ({"format": "JPEG", "mode": "RGB", "size": [400, 300], "corners": SEEN, "metadata": False, "profile": hashlib.sha256().hexdigest()}, NOTHING),
    } | PHOTO_HEADERS),
    "the gate's 500 is JSON (accepted)": {"broken: GET /api/apps/chat/forward-auth": BROKEN_500},
    "a photo has no ETag and Last-Modified (Python's change each time it is served, so no browser could use them) (accepted)": {
        step: PHOTO_HEADERS for step in [SMALL + who for who in AT_HOME]
        + [f"photo: {name}{again}" for name in ("turned", "large", "small", "grey", "cmyk", "webp", "transparent") for again in ("", " again")]
        + ["crossed: photo turned", "crossed: photo small", "photo: part of it"]
    },
    "a part of a photo (Range) can't be asked for: the whole one comes (accepted)": {"photo: part of it": {
        "/status": (206, 200), "/body": ("<100 bytes>", NOTHING), "/headers/content-length": ("100", True), "/headers/content-range": ("bytes 0-99/2928", NOTHING),
        "/photo": (NOTHING, {"format": "JPEG", "mode": "RGB", "size": [300, 200], "corners": SEEN, "metadata": False, "profile": hashlib.sha256().hexdigest()}),
    }},
    "a photo in print colours (CMYK) without a profile looks less glaring (accepted)": twice("cmyk", corners(
        [[200, 30, 30], [30, 160, 60], [31, 60, 200], [220, 200, 41]], [[200, 64, 60], [30, 115, 91], [62, 60, 128], [220, 180, 66]])),
    "any other 500 is JSON as well (accepted)": {
        f"broken: {what}": BROKEN_500 for what in ("GET /api/people/public", "GET /api/me", "GET /api/session", "POST /api/login")
    },
    "a number far too large in a path is a 422 (Python: a 500) (accepted)": {
        "delete /api/tiles/99999999999999999999": TOO_LARGE, "change 99999999999999999999: no such person": TOO_LARGE,
    },
    "a number in a path is digits alone: '1.0' and ' 1' are a 422 (accepted)": {
        f"change {path}: no such person": answers(detail("other_parent"), INVALID, (403, 422)) for path in ("1.0", "%201")
    },
    "a whole number written with .0 is no whole number (accepted)": {
        "add tile: numbers with .0": answers(detail("app_key_taken"), INVALID, (409, 422)), "wall: save number with .0": answers(WALL, INVALID, (200, 422)),
    },
    "whole degrees are answered as 47, not 47.0 (the same number in JavaScript) (accepted)": {
        "wall: save place as numbers": {"/body/latitude": (47.0, 47), "/body/longitude": (8.0, 8)},
    },
    "half a character (\\ud800) becomes U+FFFD (Python: a 500) (accepted)": {
        "add: half a character": BROKEN_500 | answers("Internal Server Error", detail("name_taken"), (500, 409)),
    },
    "a body that isn't UTF-8 is a 422 (Python: a 400) (accepted)": {
        "add: not UTF-8": answers(detail("There was an error parsing the body"), INVALID, (400, 422)),
    },
    "a body above 1 MB is a 413 (accepted)": {"add: two megabytes": {
        "/status": (409, 413), "/body/detail": ("name_taken", "request body is too large limit=1048576 bytes"),
    }},
    "a login whose ver claim is a text isn't one (only the hub's own key could make it) (accepted)": {
        "token: version as text, as cookie": {"/status": (200, 401)} | paths_of(
            {"body": {
                "id": 2, "name": "Pat", "email": "pat@example.org", "email_pending": None, "role": "PARENT", "active": True, "color": "#00aa11",
                "language": "en", "language_chosen": True, "theme": "aurora", "at_home": True, "can_edit": True,
            }}, {"body": detail("not_logged_in")}),
        "token: version as text, as app": paths_of(
            {"body": {"valid": True, "renew": False, "person": {"id": 2, "name": "Pat", "role": "PARENT", "color": "#00aa11", "language": "en", "theme": "aurora"}}},
            {"body": {"valid": False, "person": None}}),
    },
    "JSON is UTF-8 without a byte order mark, and its type names no two charsets: else a 422 (accepted)": {
        f"add: {step}": answers(detail("name_taken"), INVALID, (409, 422)) for step in ("two charsets", "in UTF-16", "with a byte order mark")
    },
    "a 405 names all methods there are in Allow (accepted)": {"first: DELETE /api/me": {"/headers/allow": ("GET", "GET, PATCH")}},
    "a slash written as %2F doesn't split a path: both 404, with another code (accepted)": {
        "people of ch%2Fat": {"/body/detail": ("Not Found", "app_not_found")},
        "photo: '..%2F..%2Fsigning-key.pem'": {"/body/detail": ("Not Found", "photo_not_found")},
    },
}
# Differences found by this check that the owner has yet to decide about, as in ALLOWED; they are printed every time
UNDECIDED = {}
# As above, but in the database: reason -> {path: (Python's, Go's)}, the paths as patterns
STORED = {
    "a new PIN's hash begins with $2a$, Python's with $2b$: the same algorithm, each reads the other's (accepted)": {r"/people/\d+/pin_hash": ("<bcrypt $2b$12$>", "<bcrypt $2a$12$>")},
    "an ended login is kept for 30 days and an hour from the logout, however old it was (accepted)": {r"/ended_logins/\d+/expires_at": ("<in 720 hours>", "<in 721 hours>")},
    "likewise, a login that was 20 days old (accepted)": {r"/ended_logins/\d+/expires_at": ("<in 240 hours>", "<in 721 hours>")},
}


def compare(python, go, what, met, earlier=0):
    """Prints how the two runs differ; returns how often beyond ALLOWED and UNDECIDED. met: the named differences met."""
    a, b = normalised(python, earlier), normalised(go, earlier)
    found, seen, steps_of = 0, Counter(), {}
    for step in [*a, *(step for step in b if step not in a)]:
        here = differences(a.get(step, NOTHING), b.get(step, NOTHING))
        reasons = [reason for group in (ALLOWED, UNDECIDED) for reason, steps in group.items() if step in steps]
        named = {path: pair for group in (ALLOWED, UNDECIDED) for reason, steps in group.items() for path, pair in steps.get(step, {}).items()}
        # Exactly those named: one that is gone isn't what is named either
        for path, x, y in here:
            if path not in named or differences([x, y], list(named[path])):
                steps_of.setdefault(repr((path, x, y)), []).append(step)
                found += 1
        for path in set(named) - {path for path, _, _ in here}:
            steps_of.setdefault(f"{path} is named as a difference, but there is none", []).append(step)
            found += 1
        for reason in reasons:
            seen[reason] += 1
            met.add(f"{reason}: {step}")
    for d, steps in steps_of.items():
        print(f"DIFFERENCE {d}  (path, Python, Go)\n    at {len(steps)} step(s): {'; '.join(steps)}")
    for title, group in (("on purpose", ALLOWED), ("TO BE DECIDED", UNDECIDED)):
        for reason in group:
            if seen[reason]:
                print(f"  {title} ({seen[reason]}x): {reason}")
    for fault in bad_422s(go):
        print(f"FAULT of Go in a 422: {fault}")
        found += 1
    print(f"{what}: {len(a)} answers compared, {found} difference(s) beyond those named")
    return found


# --- databases and mails -------------------------------------------------------------------------------------------

STORED_TIME = re.compile(r"^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{6}$")
HASH = re.compile(r"^[0-9a-f]{64}$")


def stored(data):
    """Every table's rows as they are in the file, with hashes and times by their pattern."""
    with sqlite3.connect(f"file:{data / 'hub.db'}?mode=ro", uri=True) as db:
        db.row_factory = sqlite3.Row
        now, out = datetime.now(timezone.utc).replace(tzinfo=None), {}

        def cell(row, name):
            value = row[name]
            if name == "pin_hash":
                return f"<bcrypt {value[:7]}>" if re.fullmatch(r"\$2[ab]\$12\$[./A-Za-z0-9]{53}", value) else value
            if name in ("secret_hash", "token_hash", "jti"):
                return "<hash>" if HASH.match(value) or re.fullmatch(r"[0-9a-f]{32}", value) else value
            if isinstance(value, str) and STORED_TIME.match(value):
                moment = datetime.fromisoformat(value)
                if name == "expires_at" and "created_at" in row.keys():
                    return f"{moment - datetime.fromisoformat(row['created_at'])} after created_at"
                if name == "locked_until":
                    return f"<up to {-(-(moment - now).total_seconds() // 900) * 15:.0f} minutes from now>"
                if name == "expires_at":  # ended_logins
                    return f"<in {(moment - now).total_seconds() / 3600:.0f} hours>"
                return "<a time of this check>" if timedelta(0) <= now - moment < timedelta(hours=1) else value
            return value

        for (table,) in db.execute("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name").fetchall():
            order = "tile_id, person_id" if table == "tile_access" else "rowid"
            out[table] = [{name: cell(row, name) for name in row.keys()} for row in db.execute(f"SELECT * FROM {table} ORDER BY {order}")]
        return out


def compare_stored(python, go, what, swapped=False):
    """Every reason in STORED must occur. swapped: most rows are the other backend's, so the named differences may also stand the other way round."""
    a, b = stored(python), stored(go)
    found, seen = [], Counter()
    for path, x, y in differences(a, b):
        for reason, rules in STORED.items():
            if any(re.fullmatch(pattern, path) and ((x, y) == want or swapped and (y, x) == want) for pattern, want in rules.items()):
                seen[reason] += 1
                break
        else:
            found.append((path, x, y))
            print(f"DIFFERENCE in the database {(path, x, y)}  (path, Python, Go)")
    for reason in STORED:
        if seen[reason]:
            print(f"  {'on purpose' if '(accepted)' in reason else 'TO BE DECIDED'} ({seen[reason]}x): {reason}")
        else:
            print(f"DIFFERENCE named for the database, but there is none: {reason}")
            found.append(reason)
    print(f"{what}: {sum(map(len, a.values()))} rows in {len(a)} tables compared, {len(found)} difference(s)")
    return len(found)


def compare_mails(python, go):
    a, b = ([m | {"text": re.sub(r"#token=[\w-]{43}(?=\n)", "#token=<a secret>", m["text"])} for m in settled(s)] for s in (python, go))
    found = differences(a, b)
    for d in found:
        print(f"DIFFERENCE in the mails {d}  (path, Python, Go)")
    print(f"{len(a)} mails compared, {len(found)} difference(s)")
    return len(found)


# What differs in the requests themselves: reason -> {server: {path: (Python's, Go's)}}. All requests to that server have
# exactly these
ASKED = {
    "the planner is told family-hub as User-Agent, as Open-Meteo and Resend are (accepted)": {PLANNER: {"/headers/user-agent": (PYTHON_AGENT, "family-hub")}},
    "Cloudflare's keys are asked for with the Go library's User-Agent, not Python's (accepted)": {TEAM: {"/headers/user-agent": (PYTHON_AGENT, "Go-http-client/1.1")}},
    "Go takes compressed answers and keeps connections open (accepted)": {
        server: {"/headers/accept-encoding": ("identity", "gzip"), "/headers/connection": ("close", NOTHING)} for server in (TEAM, METEO, RESEND, PLANNER)
    },
}
# And in a mail's HTML, wherever its text has one
APOSTROPHE = "an apostrophe in a mail's HTML is written &#39;, not &#x27; (the same character) (accepted)"


def compare_asked(python, go, what):
    """What the two asked other servers for (the mails sent among it), every header and the body."""

    def comparable(s):
        out = []
        for request in s.asked():
            request = request | {"headers": dict(request["headers"])}
            if request["headers"].get("content-type") == "application/json":
                request["body"] = json.loads(re.sub(r"#token=[\w-]{43}(?![\w-])", "#token=<a secret>", request["body"]))
                if request["headers"].get("content-length") == str(len(s.asked()[len(out)]["body"].encode())):
                    request["headers"]["content-length"] = "<right>"
            out.append(request)
        return out

    a, b = comparable(python), comparable(go)
    found = 0 if len(a) == len(b) else 1
    if found:
        print(f"DIFFERENCE in the number of requests to other servers: {[x['url'] for x in a]} != {[x['url'] for x in b]}")
    seen = Counter()
    for x, y in zip(a, b):
        server = x["url"].split("/")[2]
        named = {path: pair for servers in ASKED.values() for path, pair in servers.get(server, {}).items()}
        for path, mine, other in differences(x, y):
            if path in named and (mine, other) == named.pop(path):
                continue
            if (server, path) == (RESEND, "/body/html") and "&#39;" in other and mine.replace("&#x27;", "&#39;") == other:
                seen[APOSTROPHE] += 1
                continue
            print(f"DIFFERENCE in a request to {server} {(path, mine, other)}  (path, Python, Go)")
            found += 1
        for path in named:
            print(f"DIFFERENCE named for requests to {server}, but there is none: {path}")
            found += 1
        seen.update(reason for reason, servers in ASKED.items() if server in servers)
    for reason, count in seen.items():
        print(f"  {'on purpose' if '(accepted)' in reason else 'TO BE DECIDED'} ({count}x): {reason}")
    agents = {name: sorted({(r["url"].split("/")[2], r["headers"].get("user-agent")) for r in requests}) for name, requests in (("Python", a), ("Go", b))}
    for name, pairs in agents.items():
        print(f"  User-Agents of {name}: {', '.join(f'{server}: {agent}' for server, agent in pairs) or 'nothing asked'}")
    print(f"{what}: {len(a)} requests to other servers compared, {found} difference(s) beyond those named")
    return found


def mails_sent(s):
    """One mail of each kind in each language, sent for real: to the stand-in for Resend."""
    s.call("keys", "GET", "/api/keys")
    admin = s.login("login", "Admin", ADMIN_PIN)
    for name, language in (("Zoë & <Co>", "de"), ("Pat", "en")):
        s.call(f"add {name}", "POST", "/api/people", {"name": name, "pin": PIN, "language": language, "email": f"{language}@example.org"}, who=admin)
        s.call(f"{name}: confirm the address", "POST", "/api/email-confirm", {"token": s.link("confirm-email")})
        s.call(f"{name}: forgot the PIN", "POST", "/api/pin-reset", {"name": name})
        s.call(f"{name}: new PIN", "POST", "/api/pin-reset/confirm", {"token": s.link("reset-pin"), "pin": NEW_PIN})
    settled(s)


# --- crossing over -------------------------------------------------------------------------------------------------

LOCKED, COUNTED = "Noa", "李"


def leave_for_swapped(s, people):
    """What the other backend must find: a lock, wrong PINs counted, logins that go on and one that ended, open links."""
    pat, kim, ended = s.login("leave: login Pat", "Pat"), s.login("leave: login Kim", "Kim"), s.login("leave: login Kim, ended", "Kim")
    gone = ended.copy()
    s.call("leave: logout", "POST", "/api/logout", who=ended)
    known = s.login("leave: Noa's browser", LOCKED)
    known_li = s.login("leave: 李's browser", COUNTED)
    for i in range(5):
        s.login(f"leave: lock Noa {i + 1}", LOCKED, WRONG_PIN)
    for i in range(3):
        s.login(f"leave: 李, wrong {i + 1}", COUNTED, WRONG_PIN)
    s.mails_read = len(settled(s))
    s.call("leave: 李's address", "PATCH", f"/api/people/{people[COUNTED]}", {"email": "li@example.org"}, who=pat)
    confirm = s.link("confirm-email")
    s.call("leave: Pat forgot the PIN", "POST", "/api/pin-reset", {"name": "Pat"})
    s.left = {
        "pat": pat.cookies, "kim": kim.cookies, "ended": gone.cookies, "known": known.cookies, "known_li": known_li.cookies, "confirm": confirm, "reset": s.link("reset-pin"),
        "people": people, "photos": sorted(p.name for p in (s.data / "photo-cache").iterdir()),
    }


def read_all(s):
    """What everybody sees after logging in with their PIN, and the wall: equal before and after the swap. Those with
    wrong PINs counted don't log in here, which would reset them."""
    seen = {}
    names = [p["name"] for p in s.call("read: people", "GET", "/api/people/public")]
    seen["names"] = names
    for name in names:
        if name in (LOCKED, COUNTED, ""):  # "": added as spaces, and no login takes an empty name
            continue
        browser = s.login(f"read: login {name}", name, ADMIN_PIN if name == "Admin" else PIN)
        paths = ["/api/me", "/api/tiles", "/api/session?app=budget", "/api/session?app=chat", "/api/apps/budget/people", "/api/apps/chat/people"]
        if name == "Pat":
            paths += ["/api/people", "/api/tiles/manage", "/api/wall/settings"]
        seen[name] = {"login": s.status()}
        for path in paths:
            app = "session" in path or "/apps/" in path
            answer = s.call(f"read: {path} as {name}", "GET", path, who=None if app else browser, headers=bearer(browser.token) if app else None)
            seen[name][path] = [s.status(), answer]
    seen["wall"] = s.call("read: wall", "GET", "/api/wall/config")
    seen["keys"] = s.call("read: keys", "GET", "/api/keys")
    return seen


def crossed(s, left, before):
    """One backend on the other's data; returns what is wrong."""
    wrong = []

    def check(what, good):
        print(f"    {'ok   ' if good else 'WRONG'} {what}")
        if not good:
            wrong.append(what)

    def session_of(step, cookies):
        return s.call(step, "GET", "/api/session", headers=bearer(cookies["hub_session"])).get("valid")

    call = s.call
    check("the signing key is the same, as published", call("crossed: keys", "GET", "/api/keys") == before["keys"])
    valid = [session_of("crossed: Pat's login", left["pat"]), session_of("crossed: Kim's login", left["kim"])]
    print(f"    (reported, not required: logins from before the swap are {'still' if all(valid) else 'no longer'} valid)")
    pat = Browser(**left["pat"])
    call("crossed: people with the login from before", "GET", "/api/people", who=pat)
    check("it reads the other's session and manage tokens", all(valid) and s.status() == 200)
    check("the login that was ended stays ended", session_of("crossed: the ended login", left["ended"]) is False)
    after = read_all(s)
    found = differences(before, after)
    for d in found:
        print(f"      {d}  (path, before the swap, after it)")
    check(f"people, tiles, app access and wall settings are the same, as {len(after) - 3} people see them", not found)
    check("all of them log in with their PIN (Noa and 李: below)", all(v["login"] == 200 for v in after.values() if isinstance(v, dict) and "login" in v))
    cached = sorted(p.name for p in (s.data / "photo-cache").iterdir())
    for name in ("turned", "small"):
        call(f"crossed: photo {name}", "GET", f"/api/wall/photos/{photo_id(PHOTOS[name])}")
    check("the scaled photos are used on", cached == left["photos"] == sorted(p.name for p in (s.data / "photo-cache").iterdir()))

    answer = call("crossed: Noa, locked", "POST", "/api/login", {"name": LOCKED, "pin": PIN})
    detail = answer.get("detail") if isinstance(answer, dict) else None
    check("the lock is still on", s.status() == 429 and isinstance(detail, dict) and detail["code"] == "locked" and 1 <= detail["minutes"] <= 15)
    s.login("crossed: Noa at the browser known before", LOCKED, who=Browser(hub_device=left["known"]["hub_device"]))
    check("the browser known before isn't locked", s.status() == 200)
    for i in range(2):
        s.login(f"crossed: 李, wrong {i + 4}", COUNTED, WRONG_PIN)
    s.login("crossed: 李, right PIN", COUNTED)
    check("wrong PINs from before count on: three and two are a lock", s.status() == 429)
    s.login("crossed: 李 at the browser known before", COUNTED, who=Browser(hub_device=left["known_li"]["hub_device"]))
    check("李 logs in with the PIN at the browser known before", s.status() == 200)
    s.login("crossed: the one with a blank name", "")
    check("the one with a blank name can't log in, as before the swap: no login takes an empty name", s.status() == 422)

    for path in ("weather", "events"):
        call(f"crossed: {path}", "GET", f"/api/wall/{path}")
    call("crossed: through Cloudflare", "GET", "/api/me", headers=Cloudflare(s.state).headers("kim@example.org"))
    check("the confirmed address from before logs in outside", s.status() == 200)

    call("crossed: confirm 李's address", "POST", "/api/email-confirm", {"token": left["confirm"]})
    check("the address link from before works", s.status() == 200)
    call("crossed: new PIN for Pat", "POST", "/api/pin-reset/confirm", {"token": left["reset"], "pin": NEW_PIN})
    check("the PIN link from before works", s.status() == 200)
    check("the new PIN ended the old login", session_of("crossed: Pat's old login", left["pat"]) is False)
    pat = s.login("crossed: Pat, new PIN", "Pat", NEW_PIN)
    call("crossed: a change", "PATCH", f"/api/people/{left['people'][COUNTED]}", {"color": "#010203"}, who=pat)
    check("a parent manages", s.status() == 200)
    call("crossed: logout of Kim's login from before", "POST", "/api/logout", who=Browser(**left["kim"]))
    check("a login from before can be ended", session_of("crossed: Kim's old login", left["kim"]) is False)
    return wrong


# --- the hub with little set up, and with a broken database -----------------------------------------------------------


def bare(s):
    call = s.call
    page = {"Accept": "text/html", "X-Forwarded-Uri": "/x"}
    admin = s.login("login", "Admin", ADMIN_PIN)
    for path in ("/api/config", "/api/keys", "/api/me", "/api/wall/config", "/api/wall/weather", "/api/wall/events", "/api/wall/photos",
                 "/api/wall/photos/0123456789abcdef", "/api/wall/settings"):
        call(path, "GET", path, who=admin)
    call("wall under any name", "GET", "/api/wall/config", headers={"Host": "evil.example.org"})
    call("add Kim", "POST", "/api/people", {"name": "Kim", "pin": PIN, "email": "kim@example.org"}, who=admin)
    call("forgot", "POST", "/api/pin-reset", {"name": "Kim"})
    call("outside", "GET", "/api/me", headers=Cloudflare(s.state).headers("kim@example.org"))
    call("tile", "POST", "/api/tiles", TILE | {"app_key": "chat", "people": [1]}, who=admin)
    kim = s.login("login Kim", "Kim")
    for name, browser in (("nobody", None), ("Admin", admin), ("Admin in the last week", s.aged(admin, 3 * DAY)), ("Kim", kim)):
        call(f"gate as {name}", "GET", "/api/apps/chat/forward-auth", who=browser, headers=page)
    call("gate of nothing", "GET", "/api/apps/nothing/forward-auth", headers=page)
    call("renewed", "GET", "/api/me", who=s.aged(admin, 3 * DAY))
    call("change me", "PATCH", "/api/me", {"theme": "light"}, who=admin)
    call("own PIN", "PUT", "/api/me/pin", {"old_pin": ADMIN_PIN, "pin": PIN}, who=admin)
    call("logout", "POST", "/api/logout", who=admin.copy())
    # The last step: a database without its people
    with sqlite3.connect(s.data / "hub.db") as db:
        db.execute("ALTER TABLE people RENAME TO lost")
    for method, path, body in (
        ("GET", "/health", None), ("GET", "/api/config", None), ("GET", "/api/people/public", None), ("GET", "/api/me", None), ("GET", "/api/session", None),
        ("GET", "/api/apps/chat/forward-auth", None), ("POST", "/api/login", {"name": "Kim", "pin": PIN}), ("GET", "/api/wall/config", None),
    ):
        call(f"broken: {method} {path}", method, path, body, who=kim)


# --- the modes ---------------------------------------------------------------------------------------------------


class Covered:
    """The routes and refusal codes both backends met so far, kept in the state folder from mode to mode."""

    def __init__(self, state):
        self.path = state / "covered.json"
        seen = json.loads(self.path.read_text()) if self.path.exists() else {"python": [], "go": [], "codes": {}, "met": [], "routes": {}}
        self.met, self.routes = set(seen["met"]), seen["routes"]
        self.done, self.codes = {n: set(seen[n]) for n in ("python", "go")}, {n: set(seen["codes"].get(n, [])) for n in ("python", "go")}
        python = "".join(file.read_text() for file in (ROOT / "backend/app").glob("*.py"))
        go = "".join(file.read_text() for file in (ROOT / "backend-go/internal").rglob("*.go") if not file.name.endswith("_test.go"))
        self.all_codes = {
            "python": set(re.findall(r'api_error\([^"]*"([a-z_]+)"', python)),
            "go": set(re.findall(r'(?:apierr\.New|\.refuse)\([^"\n]*"([a-z_]+)"', go)),
        }
        # Go's own list, which its test suite keeps true
        self.routes["go"] = (ROOT / "backend-go/internal/api/testdata/routes.txt").read_text().splitlines()

    def note(self, python, go):
        document = json.loads(python.raw("GET", "/openapi.json", headers={"Host": HOST})[2])
        self.routes["python"] = [f"{method.upper()} {path}" for path, methods in document["paths"].items() for method in methods]
        for name, s in (("python", python), ("go", go)):
            # /api/tiles/order before /api/tiles/{tile_id}
            routes = sorted({plain(route) for route in self.routes[name]}, key=lambda route: route.count("{"))
            for record in s.records:
                for route in routes:
                    if re.fullmatch(route.replace("{}", "[^/]+"), f"{record['method']} {record['path']}"):
                        # Met is one that did what it is for; the gate also when it sends a page to the login
                        if 200 <= record["status"] < 300 or record["status"] == 302 and route.endswith("/forward-auth"):
                            self.done[name].add(route)
                        break
                detail = record["body"].get("detail") if isinstance(record.get("body"), dict) else None
                code = detail.get("code") if isinstance(detail, dict) else detail
                if isinstance(code, str) and re.fullmatch("[a-z_]+", code):
                    self.codes[name].add(code)
        self.path.write_text(json.dumps({
            "met": sorted(self.met), "routes": self.routes, "codes": {n: sorted(c) for n, c in self.codes.items()},
        } | {n: sorted(d) for n, d in self.done.items()}))

    def missing(self):
        named = {f"{reason}: {step}" for group in (ALLOWED, UNDECIDED) for reason, steps in group.items() for step in steps}
        routes = {name: {plain(route) for route in found} for name, found in self.routes.items()}
        gaps = [f"a named difference, {name}" for name in sorted(named - self.met)]
        for what, there, met in (("route", routes, self.done), ("refusal code", self.all_codes, self.codes)):
            gaps += [f"{what} {x}, which only one of them has" for x in sorted(there["python"] ^ there["go"])]
            for name in there:
                gaps += [f"{what} {x} of {name}" for x in sorted(there[name] - met[name])]
                gaps += [f"{what} {x}, met, but not in the list of {name}" for x in sorted(met[name] - there[name])]
            print(f"{len(met['python'] & met['go'] & there['python'])} of {len(there['python'] | there['go'])} {what}s met with both")
        for gap in gaps:
            print(f"NOT MET: {gap}")
        return len(gaps) + (not all(routes.values())) + (not all(self.all_codes.values()))


def plain(route):
    """A route without its parameters' names."""
    return re.sub(r"\{\w+\}", "{}", route)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("mode", choices=("photos", "fakes", "session", "swapped", "mails", "bare"))
    parser.add_argument("--state", required=True, type=Path, help="the folder kept between the modes")
    parser.add_argument("--tls", type=int, help="fakes: the port of the stand-ins for servers outside")
    parser.add_argument("--planner", type=int, help="fakes: the fake planner's port")
    parser.add_argument("--proxy", action="append", help="fakes: <address>:<port> the proxy listens at")
    parser.add_argument("--python", help="<host>:<port>:<data folder>:<outbox, or - if it sends its mails>")
    parser.add_argument("--go", help="likewise")
    args = parser.parse_args()
    state = args.state
    if args.mode == "photos":
        make_photos(state / "photos")
        return 0
    if args.mode == "fakes":
        fakes(state, args.tls, args.planner, args.proxy)
        return 0

    def side(text):
        host, port, data, outbox = text.split(":")
        return Session(host, int(port), Path(data), state, Path(outbox) if outbox != "-" else None)

    covered, found = Covered(state), 0
    python, go = side(args.python), None
    kept, secrets = state / "left.json", state / "secrets.json"

    def both(work):
        """Python's whole run, then Go's: what each asks other servers for is told apart by that."""
        nonlocal go
        work(python)
        python_asked = python.asked()
        python.asked = lambda: python_asked
        go = side(args.go)
        work(go)

    if args.mode == "session":
        def work(s):
            run(s, Cloudflare(state))
            s.before = read_all(s)

        both(work)
        found += compare(python.records, go.records, "the session", covered.met)
        found += compare_mails(python, go)
        found += compare_asked(python, go, "the session")
        found += compare_stored(python.data, go.data, "after the session")
        kept.write_text(json.dumps({name: {"left": s.left, "before": s.before} for name, s in (("python", python), ("go", go))}))
    elif args.mode == "swapped":
        left = json.loads(kept.read_text())

        def work(s):
            nonlocal found
            print("  Python on Go's data" if s is python else "  Go on Python's data")
            found += len(crossed(s, **left["go" if s is python else "python"]))

        both(work)
        found += compare(python.records, go.records, "after the swap", covered.met, earlier=3600)
        found += compare_asked(python, go, "after the swap")
        found += compare_stored(python.data, go.data, "after the swap", swapped=True)
    elif args.mode == "mails":
        both(mails_sent)
        found += compare(python.records, go.records, "mails sent", covered.met)
        found += compare_asked(python, go, "mails sent")
    else:
        both(bare)
        found += compare(python.records, go.records, "the bare hub", covered.met)
        found += compare_asked(python, go, "the bare hub")
    covered.note(python, go)
    if args.mode == "bare":
        found += covered.missing()
    known = set(json.loads(secrets.read_text())) if secrets.exists() else set()
    secrets.write_text(json.dumps(sorted(known | python.secrets | go.secrets | {RESEND_KEY})))
    return DIFFERENT if found else 0


if __name__ == "__main__":
    sys.exit(main())
