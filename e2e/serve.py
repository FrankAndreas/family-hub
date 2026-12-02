"""The browser tests' backend: the hub as on the NAS, but with cheap PIN hashes (as in the backend tests), so the many
logins don't each wait a quarter of a second for bcrypt. Never used outside the tests."""

import functools
import os
from pathlib import Path

import bcrypt
import uvicorn
from PIL import Image

bcrypt.gensalt = functools.partial(bcrypt.gensalt, rounds=4)

if __name__ == "__main__":
    # The wall's photo frame: two photos in a fresh folder (PHOTO_DIR), one in a subfolder
    if os.environ.get("PHOTO_DIR"):
        for name, colour in (("one.jpg", "steelblue"), ("sub/two.jpg", "darkorange")):
            path = Path(os.environ["PHOTO_DIR"]) / name
            path.parent.mkdir(parents=True, exist_ok=True)
            Image.new("RGB", (800, 600), colour).save(path)
    # Started in backend/: the app is imported from there
    uvicorn.run("app.main:app", port=8110, app_dir=".")
