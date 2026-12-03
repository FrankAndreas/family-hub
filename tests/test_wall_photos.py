"""The wall's photo frame: photos from a read-only folder and its subfolders, scaled, metadata dropped."""

import io
import os

import pytest
from PIL import Image

from helpers import THROUGH_TUNNEL

from app import wall_photos


def photo(path, size=(400, 300), exif=None, data=None):
    path.parent.mkdir(parents=True, exist_ok=True)
    if data is not None:
        path.write_bytes(data)
        return path
    kwargs = {"exif": exif} if exif is not None else {}
    Image.new("RGB", size, "red").save(path, format=Image.registered_extensions()[path.suffix.lower()], **kwargs)
    return path


@pytest.fixture
def folder(tmp_path, configure):
    root = tmp_path / "photos"
    root.mkdir()
    configure(PHOTO_DIR=str(root), DATA_DIR=str(tmp_path / "data"))
    wall_photos.clear()
    yield root
    wall_photos.clear()


def ids(client) -> list[str]:
    return client.get("/api/wall/photos").json()["ids"]


def test_scan_recursive_and_skips(client, folder):
    photo(folder / "a.jpg")
    photo(folder / "sub" / "b.PNG")
    photo(folder / "sub" / "deeper" / "c.jpeg")
    photo(folder / "@eaDir" / "x.jpg")
    photo(folder / "#recycle" / "y.jpg")
    photo(folder / "#snapshot" / "z.jpg")
    photo(folder / ".hidden.jpg")
    photo(folder / ".hidden" / "h.jpg")
    (folder / "clip.mov").write_bytes(b"movie")
    assert len(ids(client)) == 3


def test_ids_hide_paths(client, folder):
    photo(folder / "Ferien 2026" / "strand.jpg")
    body = client.get("/api/wall/photos").text
    assert "strand" not in body and "Ferien" not in body and "/" not in "".join(ids(client))


def test_scaled_fits_and_drops_exif(client, folder):
    exif = Image.Exif()
    exif[0x0112] = 6  # orientation: turned 90°, so the result is portrait
    exif[0x8825] = {1: "N", 2: (47.0, 22.0, 36.0)}  # GPS
    photo(folder / "big.jpg", size=(4000, 3000), exif=exif)
    answer = client.get(f"/api/wall/photos/{ids(client)[0]}")
    assert answer.status_code == 200
    assert answer.headers["content-type"] == "image/jpeg"
    assert "max-age=86400" in answer.headers["cache-control"]
    image = Image.open(io.BytesIO(answer.content))
    assert image.width <= 1920 and image.height <= 1440
    assert image.height > image.width
    assert len(image.getexif()) == 0


def test_small_photo_not_enlarged(client, folder):
    photo(folder / "small.png", size=(200, 100))
    image = Image.open(io.BytesIO(client.get(f"/api/wall/photos/{ids(client)[0]}").content))
    assert image.size == (200, 100) and image.format == "JPEG"


def test_cache_reused(client, folder, monkeypatch):
    photo(folder / "a.jpg")
    photo_id = ids(client)[0]
    client.get(f"/api/wall/photos/{photo_id}")
    opened = []
    real_open = Image.open
    monkeypatch.setattr(wall_photos.Image, "open", lambda *a, **k: opened.append(a) or real_open(*a, **k))
    assert client.get(f"/api/wall/photos/{photo_id}").status_code == 200
    assert opened == []


def test_unknown_id_404(client, folder):
    photo(folder / "a.jpg")
    assert client.get("/api/wall/photos/0123456789abcdef").status_code == 404
    assert client.get("/api/wall/photos/..%2F..%2Fetc%2Fpasswd").status_code == 404


def test_unreadable_photo_is_404(client, folder):
    photo(folder / "broken.jpg", data=b"not a photo")
    gone = photo(folder / "gone.jpg")
    found = ids(client)
    gone.unlink()
    assert [client.get(f"/api/wall/photos/{i}").status_code for i in found] == [404, 404]


def test_rescanned_after_10_minutes(client, folder, monkeypatch):
    now = [1000.0]
    monkeypatch.setattr(wall_photos, "_now", lambda: now[0])
    photo(folder / "a.jpg")
    assert len(ids(client)) == 1
    photo(folder / "b.jpg")
    assert len(ids(client)) == 1
    now[0] += 10 * 60 + 1
    assert len(ids(client)) == 2


def test_prune_keeps_under_limit(tmp_path):
    cache = tmp_path / "cache"
    cache.mkdir()
    for age, name in enumerate(("old", "mid", "new")):
        path = cache / f"{name}.jpg"
        path.write_bytes(b"x" * 600)
        os.utime(path, (1000 + age, 1000 + age))
    wall_photos.prune(cache, limit_bytes=1300)
    assert sorted(p.stem for p in cache.iterdir()) == ["mid", "new"]


def test_no_folder_404(client, configure):
    configure(PHOTO_DIR=None)
    assert client.get("/api/wall/photos").status_code == 404


def test_refused_through_tunnel(client, folder):
    photo(folder / "a.jpg")
    photo_id = ids(client)[0]
    assert client.get("/api/wall/photos", headers=THROUGH_TUNNEL).status_code == 403
    assert client.get(f"/api/wall/photos/{photo_id}", headers=THROUGH_TUNNEL).status_code == 403


def test_colour_profile_kept(client, folder):
    """iPhone photos are Display P3: without their profile they look washed out (the profile is no private data)."""
    from PIL import ImageCms

    profile = ImageCms.ImageCmsProfile(ImageCms.createProfile("sRGB")).tobytes()
    path = folder / "p3.jpg"
    Image.new("RGB", (400, 300), "red").save(path, icc_profile=profile)
    image = Image.open(io.BytesIO(client.get(f"/api/wall/photos/{ids(client)[0]}").content))
    assert image.info.get("icc_profile") == profile


def test_large_jpeg_decoded_reduced(client, folder, monkeypatch):
    """A camera JPEG is decoded at a reduced size (draft), not at full size, on the NAS's small CPU."""
    from PIL import JpegImagePlugin

    asked = []
    real_draft = JpegImagePlugin.JpegImageFile.draft

    def draft(self, mode, size):
        asked.append((mode, size))
        return real_draft(self, mode, size)

    monkeypatch.setattr(JpegImagePlugin.JpegImageFile, "draft", draft)
    photo(folder / "camera.jpg", size=(4000, 3000))
    image = Image.open(io.BytesIO(client.get(f"/api/wall/photos/{ids(client)[0]}").content))
    assert asked == [("RGB", (1920, 1440))]
    assert image.size == (1920, 1440)


def test_broken_photo_not_decoded_again(client, folder, monkeypatch):
    photo(folder / "broken.jpg", data=b"not a photo")
    photo_id = ids(client)[0]
    assert client.get(f"/api/wall/photos/{photo_id}").status_code == 404
    opened = []
    real_open = Image.open
    monkeypatch.setattr(wall_photos.Image, "open", lambda *a, **k: opened.append(a) or real_open(*a, **k))
    assert client.get(f"/api/wall/photos/{photo_id}").status_code == 404
    assert opened == []


def test_fixed_photo_shown_again(client, folder):
    """A broken file that is replaced (new size and time) is tried again."""
    broken = photo(folder / "later.jpg", data=b"not a photo")
    photo_id = ids(client)[0]
    assert client.get(f"/api/wall/photos/{photo_id}").status_code == 404
    photo(broken)
    os.utime(broken, (2_000_000_000, 2_000_000_000))
    assert client.get(f"/api/wall/photos/{photo_id}").status_code == 200


needs_permissions = pytest.mark.skipif(os.geteuid() == 0, reason="root reads every folder")


@needs_permissions
def test_unreadable_folder_logged(client, folder, caplog):
    photo(folder / "a.jpg")
    folder.chmod(0)
    try:
        assert ids(client) == []
    finally:
        folder.chmod(0o755)
    assert "The photo folder can't be read (PermissionError)" in caplog.text


@needs_permissions
def test_unreadable_subfolder_logged_others_shown(client, folder, caplog):
    photo(folder / "a.jpg")
    photo(folder / "private" / "b.jpg")
    (folder / "private").chmod(0)
    try:
        assert len(ids(client)) == 1
    finally:
        (folder / "private").chmod(0o755)
    assert "The photo folder private can't be read (PermissionError)" in caplog.text
