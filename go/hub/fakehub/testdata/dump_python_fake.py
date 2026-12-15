"""Dumps the Python fake hub's raw answers (status, body) for a matrix of callers and paths into
python_fake_answers.json, the golden file TestGoFakeAnswersLikeThePythonFake compares the Go fake with.

The Python fake is this repository's (client/family_hub_client/fake.py); run it from the repository root:

    PYTHONPATH=client python go/hub/fakehub/testdata/dump_python_fake.py
"""

import json
import pathlib

from family_hub_client import HubClient
from family_hub_client.fake import FakeHub, cloudflare_token, token

PATHS = [
    "/api/session",
    "/api/session?app=budget",
    "/api/session?app=nope",
    "/api/session?app=",
    "/api/apps/budget/people",
    "/api/apps/nope/people",
    "/api/apps/bud%67et/people",
    "/api/apps/budget/people/",
    "/api/elsewhere",
]
IP = "203.0.113.7"

fake = FakeHub(HubClient("budget"))
fake.add("Mama", role="PARENT", color="#f59e0b", id=5)
fake.add("anna", role="CHILD", id=2)
fake.add("Lena", role="CHILD", id=9, language="en", theme="daely")
fake.add("Max", role="CHILD", access=False, id=3)
fake.renewing = {"Lena"}

callers = {}
for name in ("Mama", "anna", "Lena", "Max"):
    callers[f"home {name}"] = {"Authorization": f"Bearer {token(name)}"}
callers["home made-up"] = {"Authorization": "Bearer made-up"}
callers["home lowercase bearer"] = {"Authorization": f"bearer {token('Mama')}"}
callers["home basic scheme"] = {"Authorization": f"Basic {token('Mama')}"}
callers["home empty bearer"] = {"Authorization": "Bearer "}
callers["no headers"] = {}
for name in ("Mama", "Lena", "Max"):
    callers[f"outside {name}"] = {"Cf-Access-Jwt-Assertion": cloudflare_token(name), "Cf-Connecting-Ip": IP}
callers["outside hub token"] = {"Cf-Access-Jwt-Assertion": token("Mama"), "Cf-Connecting-Ip": IP}
callers["outside made-up"] = {"Cf-Access-Jwt-Assertion": "made-up", "Cf-Connecting-Ip": IP}
callers["outside bearer only"] = {"Authorization": f"Bearer {token('Mama')}", "Cf-Connecting-Ip": IP}

answers = []
for label, headers in callers.items():
    for path in PATHS:
        status, body = fake(path, headers)
        answers.append({"caller": label, "headers": headers, "path": path, "status": status, "body": body})

out = pathlib.Path(__file__).with_name("python_fake_answers.json")
out.write_text(json.dumps(answers, indent=1, sort_keys=True) + "\n")
print(len(answers), "answers")
