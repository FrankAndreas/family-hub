"""Writes casefold.json: every code point Python's str.casefold() changes, with what it becomes (the expected values of
TestCasefoldAsPython). New Unicode versions add some, so it is written by the Python the former Python backend's
image had, whose name keys are in the databases:

    docker run --rm --user "$(id -u):$(id -g)" -v "$PWD/backend/internal/pytext/testdata":/t \\
        python:3.15-slim python /t/dump_casefold.py
"""

import json
import sys
import unicodedata
from pathlib import Path

folds = {chr(c): chr(c).casefold() for c in range(sys.maxunicode + 1) if chr(c).casefold() != chr(c)}
out = {"unicode": unicodedata.unidata_version, "folds": folds}
Path(__file__).with_name("casefold.json").write_text(json.dumps(out, indent=0) + "\n")
