"""The client's tests (client/): the package on the path, and the hub as it runs, for the tests that hold the client and
its fake against the hub's answers.

`hub` is a fresh hub in a container of its image: HUB_IMAGE, or built from backend/ when that isn't set. Its port is
published on 127.0.0.1 alone, and it runs as this user with its data folder in the test's temporary folder. Cloudflare
Access is on, with a test key: the hub fetches the key from a server of this test (TLS, with a certificate of the
test's own that the container trusts), which it reaches as the Docker network's gateway. Invented people only: the
repository is public."""

import datetime
import json
import os
import socket
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
# The apps' client package, tested here against the hub itself
sys.path.insert(0, str(ROOT / "client"))

import jwt  # noqa: E402
import pytest  # noqa: E402
from cryptography import x509  # noqa: E402
from cryptography.hazmat.primitives import hashes, serialization  # noqa: E402
from cryptography.hazmat.primitives.asymmetric import ec, rsa  # noqa: E402
from cryptography.x509.oid import NameOID  # noqa: E402

ADMIN_PIN = "1234"
# The hub's own pages send it with every change; another site can't make a browser send it
APP_HEADER = {"X-Requested-With": "hub"}
# Cloudflare Access: the hub's audience tag, and the test key that plays Cloudflare's
CF_AUD = "aud-of-the-hub"
CF_HOST = "cloudflare.test"
CF_KEY = rsa.generate_private_key(public_exponent=65537, key_size=2048)
CF_KID = "test-kid"


def _docker(*args: str) -> str:
    return subprocess.run(["docker", *args], check=True, capture_output=True, text=True).stdout.strip()


@pytest.fixture(scope="session")
def hub_image() -> str:
    image = os.environ.get("HUB_IMAGE")
    if not image:
        image = "family-hub-backend:client-tests"
        built = subprocess.run(
            ["docker", "build", "-q", "-t", image, str(ROOT / "backend")], capture_output=True, text=True
        )
        if built.returncode != 0:
            pytest.fail(f"docker build of backend/ failed:\n{built.stdout}{built.stderr}")
    return image


def _certificates(folder: Path) -> tuple[Path, Path, Path]:
    """A CA of this test (ca.pem, which the container trusts) and the certificate it signs for CF_HOST."""
    now = datetime.datetime.now(datetime.timezone.utc)
    ca_key = ec.generate_private_key(ec.SECP256R1())
    ca_name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "family-hub client tests")])
    ca = (
        x509.CertificateBuilder()
        .subject_name(ca_name)
        .issuer_name(ca_name)
        .public_key(ca_key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - datetime.timedelta(minutes=5))
        .not_valid_after(now + datetime.timedelta(days=1))
        .add_extension(x509.BasicConstraints(ca=True, path_length=0), critical=True)
        .add_extension(x509.KeyUsage(False, False, False, False, False, True, True, False, False), critical=True)
        .sign(ca_key, hashes.SHA256())
    )
    key = ec.generate_private_key(ec.SECP256R1())
    cert = (
        x509.CertificateBuilder()
        .subject_name(x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, CF_HOST)]))
        .issuer_name(ca_name)
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - datetime.timedelta(minutes=5))
        .not_valid_after(now + datetime.timedelta(days=1))
        .add_extension(x509.SubjectAlternativeName([x509.DNSName(CF_HOST)]), critical=False)
        .add_extension(x509.ExtendedKeyUsage([x509.oid.ExtendedKeyUsageOID.SERVER_AUTH]), critical=False)
        .sign(ca_key, hashes.SHA256())
    )
    paths = folder / "ca.pem", folder / "cert.pem", folder / "key.pem"
    paths[0].write_bytes(ca.public_bytes(serialization.Encoding.PEM))
    paths[1].write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    paths[2].write_bytes(
        key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption())
    )
    return paths


class _Certs(BaseHTTPRequestHandler):
    """Cloudflare Access's public keys, as https://<team>/cdn-cgi/access/certs answers them."""

    def do_GET(self):
        if self.path != "/cdn-cgi/access/certs":
            self.send_error(404)
            return
        jwk = json.loads(jwt.algorithms.RSAAlgorithm.to_jwk(CF_KEY.public_key()))
        body = json.dumps({"keys": [{**jwk, "kid": CF_KID, "alg": "RS256"}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


@pytest.fixture(scope="session")
def cloudflare(tmp_path_factory):
    """Cloudflare's keys over TLS, on the address under which containers reach this machine (the bridge network's
    gateway): returns the CA's file and the team domain (CF_HOST:<port>)."""
    folder = tmp_path_factory.mktemp("cloudflare")
    ca, cert, key = _certificates(folder)
    gateway = _docker("network", "inspect", "bridge", "-f", "{{(index .IPAM.Config 0).Gateway}}")
    server = ThreadingHTTPServer((gateway, 0), _Certs)
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(cert, key)
    server.socket = context.wrap_socket(server.socket, server_side=True)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    yield ca, f"{CF_HOST}:{server.server_address[1]}"
    server.shutdown()
    server.server_close()


class Hub:
    """The running hub, asked over HTTP."""

    def __init__(self, container: str, url: str, data: Path, team: str):
        self.container = container
        self.url = url
        self.data = data
        self.team = team
        self._admin: dict[str, str] = {}

    def call(self, method: str, path: str, body=None, headers=None) -> tuple[int, object, list[str]]:
        """Status, JSON answer (None without one) and the Set-Cookie lines."""
        data = None if body is None else json.dumps(body).encode()
        all_headers = {**APP_HEADER, **({"Content-Type": "application/json"} if data else {}), **(headers or {})}
        request = urllib.request.Request(self.url + path, data=data, headers=all_headers, method=method)
        try:
            with urllib.request.urlopen(request, timeout=10) as response:
                status, raw, cookies = response.status, response.read(), response.headers.get_all("Set-Cookie") or []
        except urllib.error.HTTPError as error:
            status, raw, cookies = error.code, error.read(), error.headers.get_all("Set-Cookie") or []
        return status, json.loads(raw) if raw else None, cookies

    def get(self, path: str, headers: dict[str, str]) -> tuple[int, object]:
        """As HubClient's transport asks: the status, and the answer if it is a 200."""
        status, answer, _ = self.call("GET", path, headers=headers)
        return status, answer if status == 200 else None

    def log_in(self, name: str, pin: str = "5678") -> dict[str, str]:
        """Logs in at home; returns the cookies the hub set, by name."""
        status, answer, lines = self.call("POST", "/api/login", {"name": name, "pin": pin})
        assert status == 200, answer
        return dict(line.split(";", 1)[0].split("=", 1) for line in lines)

    def token(self, name: str, pin: str = "5678") -> str:
        """The person's login, the hub_session cookie that the apps get."""
        return self.log_in(name, pin)["hub_session"]

    def _as_admin(self, method: str, path: str, body: dict) -> dict:
        if not self._admin:
            self._admin = self.log_in("Admin", ADMIN_PIN)
        cookie = "; ".join(f"{name}={value}" for name, value in self._admin.items())
        status, answer, _ = self.call(method, path, body, {"Cookie": cookie})
        assert status == 201, answer
        assert isinstance(answer, dict)
        return answer

    def add_person(self, name: str, role: str = "CHILD", email=None, color=None) -> int:
        """A person with PIN 5678, added by the Admin, their address confirmed; returns their id."""
        body = {"name": name, "pin": "5678", "role": role, "email": email, "color": color}
        added = self._as_admin("POST", "/api/people", body)["id"]
        if email:
            self.confirm_email(name)
        return added

    def confirm_email(self, name: str) -> None:
        """Opens the confirmation link of the person's new address, which the hub prints on the NAS."""
        link = _docker("exec", self.container, "hub", "confirm-email", name).splitlines()[1]
        status, answer, _ = self.call("POST", "/api/email-confirm", {"token": link.split("#token=", 1)[1]})
        assert status == 200, answer

    def add_app(self, key: str, people: list[int], share_email: bool = False) -> None:
        """The app with this key on the start page, for these people."""
        body = {
            "name": key.title(),
            "local_url": f"https://{key}.local.example.ch",
            "app_key": key,
            "people": people,
            "share_email": share_email,
        }
        self._as_admin("POST", "/api/tiles", body)

    def ending_in(self, token: str, days: int) -> str:
        """The same login, signed again with the hub's key (in its data folder), ending in this many days."""
        key = serialization.load_pem_private_key((self.data / "signing-key.pem").read_bytes(), password=None)
        claims = jwt.decode(token, options={"verify_signature": False})
        claims["exp"] = int(time.time()) + days * 86400
        return jwt.encode(claims, key, algorithm="EdDSA", headers={"kid": jwt.get_unverified_header(token)["kid"]})

    def cloudflare_token(self, email: str) -> str:
        """A Cloudflare Access token, as Cloudflare would sign it for this address."""
        claims = {"email": email, "aud": [CF_AUD], "iss": f"https://{self.team}", "exp": int(time.time()) + 3600}
        return jwt.encode(claims, CF_KEY, algorithm="RS256", headers={"kid": CF_KID})


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


@pytest.fixture
def hub(hub_image, cloudflare, tmp_path):
    """A fresh hub (Admin with PIN 1234 alone), with Cloudflare Access on."""
    ca, team = cloudflare
    data = tmp_path / "data"
    data.mkdir()
    name = f"hub-client-tests-{uuid.uuid4().hex[:8]}"
    env = {
        "DATABASE_URL": f"sqlite:///{data}/hub.db",
        "DATA_DIR": str(data),
        "INITIAL_ADMIN_PIN": ADMIN_PIN,
        "DEFAULT_LANGUAGE": "de",
        # Plain http: a Secure cookie would never come back
        "COOKIE_INSECURE": "1",
        "CF_TEAM_DOMAIN": team,
        "CF_AUDIENCE": f"{CF_AUD}, aud-of-the-apps",
        # Go trusts the test's CA instead of the system's
        "SSL_CERT_FILE": "/test-ca.pem",
    }
    port = _free_port()
    # fmt: off
    _docker(
        "run", "-d", "--name", name, "-p", f"127.0.0.1:{port}:8000", "--user", f"{os.getuid()}:{os.getgid()}",
        "--add-host", f"{CF_HOST}:host-gateway", "-v", f"{data}:{data}", "-v", f"{ca}:/test-ca.pem:ro",
        *(arg for key, value in env.items() for arg in ("-e", f"{key}={value}")),
        hub_image,
    )
    # fmt: on
    try:
        running = Hub(name, f"http://127.0.0.1:{port}", data, team)
        deadline = time.monotonic() + 30
        while True:
            try:
                if running.call("GET", "/health")[0] == 200:
                    break
            except OSError, ValueError:
                pass
            if time.monotonic() > deadline:
                logs = subprocess.run(["docker", "logs", name], capture_output=True, text=True)
                pytest.fail(f"the hub didn't start:\n{logs.stdout}{logs.stderr}")
            time.sleep(0.2)
        yield running
    finally:
        subprocess.run(["docker", "rm", "-f", name], capture_output=True)
