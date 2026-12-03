"""The wall's photo frame (spec 2026-12-02 wall view): photos from a folder mounted read-only (PHOTO_DIR) and all its
subfolders, served scaled to screen size with their metadata (GPS, camera) dropped, from a cache in the data folder.
The page knows a photo only by an opaque id; no path ever comes from a request."""

import hashlib
import logging
import os
import random
import threading
import time
from pathlib import Path

from PIL import Image, ImageOps

from . import config

try:  # iPhone photos (HEIC); without the plugin they are left out
    from pillow_heif import register_heif_opener

    register_heif_opener()
    HEIF = True
except ImportError:  # pragma: no cover
    HEIF = False

logger = logging.getLogger(__name__)

RESCAN = 10 * 60
SIZE = (1920, 1440)
QUALITY = 80
CACHE_LIMIT = 500 * 2**20
SUFFIXES = {".jpg", ".jpeg", ".png", ".webp"} | ({".heic", ".heif"} if HEIF else set())
# Synology's thumbnails, recycle bin and snapshots
SKIPPED_FOLDERS = {"@eaDir", "#recycle", "#snapshot"}

_lock = threading.Lock()
# What the last scan found: id -> path relative to the folder, the folder and when
_scan: dict = {"root": None, "at": None, "photos": {}}
# Photos that couldn't be read, by their cache key (a replaced file has a new one and is tried again)
_failed: set[str] = set()


def _now() -> float:
    return time.monotonic()


def clear() -> None:
    with _lock:
        _scan.update(root=None, at=None, photos={})
        _failed.clear()


def photo_id(relative: str) -> str:
    return hashlib.sha256(relative.encode()).hexdigest()[:16]


def _walk(root: Path) -> dict[str, str]:
    found = {}

    # os.walk skips a folder it can't open without a word: the root makes the whole scan fail, a subfolder is logged
    def unreadable(error: OSError) -> None:
        if Path(error.filename) == root:
            raise error
        relative = Path(error.filename).relative_to(root).as_posix()
        logger.warning("The photo folder %s can't be read (%s)", relative, type(error).__name__)

    for folder, folders, files in os.walk(root, onerror=unreadable):
        folders[:] = [f for f in folders if not f.startswith(".") and f not in SKIPPED_FOLDERS]
        for name in files:
            if not name.startswith(".") and Path(name).suffix.lower() in SUFFIXES:
                relative = (Path(folder) / name).relative_to(root).as_posix()
                found[photo_id(relative)] = relative
    return found


def _photos() -> tuple[Path | None, dict[str, str]]:
    root = config.settings().photo_dir
    if root is None:
        return None, {}
    now = _now()
    with _lock:
        if _scan["root"] == root and _scan["at"] is not None and now - _scan["at"] < RESCAN:
            return root, _scan["photos"]
    try:
        found = _walk(root)
    except OSError as error:
        logger.warning("The photo folder can't be read (%s)", type(error).__name__)
        found = {}
    with _lock:
        _scan.update(root=root, at=now, photos=found)
    return root, found


def photo_ids() -> list[str] | None:
    """The photos' ids in random order; None without a photo folder."""
    root, found = _photos()
    if root is None:
        return None
    ids = list(found)
    random.shuffle(ids)
    return ids


def _cache_dir() -> Path:
    return config.data_dir() / "photo-cache"


def prune(cache: Path, limit_bytes: int = CACHE_LIMIT) -> None:
    """The least recently served photos go until the cache is under the limit (a serve touches the file's mtime: atime
    isn't kept on many NAS volumes)."""
    entries = []
    for path in cache.glob("*.jpg"):
        try:
            entries.append((path.stat().st_mtime, path.stat().st_size, path))
        except OSError:
            continue
    total = sum(size for _, size, _ in entries)
    for _, size, path in sorted(entries):
        if total <= limit_bytes:
            break
        path.unlink(missing_ok=True)
        total -= size


def _make(source: Path, target: Path) -> None:
    with Image.open(source) as original:
        # The colour profile stays (iPhone photos are Display P3); it is no private data
        profile = original.info.get("icc_profile")
        # A camera JPEG is decoded at a fraction of its size right away (the NAS's CPU is small); others ignore it
        original.draft("RGB", SIZE)
        turned = ImageOps.exif_transpose(original)
        turned.thumbnail(SIZE)
        scaled = turned.convert("RGB")
    partial = target.with_suffix(f".{os.getpid()}.{threading.get_ident()}.tmp")
    # No exif= : the metadata (GPS, camera) stays behind
    scaled.save(partial, "JPEG", quality=QUALITY, **({"icc_profile": profile} if profile else {}))
    partial.replace(target)


def scaled(photo: str) -> Path | None:
    """The photo, scaled and without metadata, from the cache (made the first time); None if unknown or unreadable."""
    root, found = _photos()
    relative = found.get(photo)
    if root is None or relative is None:
        return None
    source = root / relative
    try:
        info = source.stat()
    except OSError:
        return None
    cache = _cache_dir()
    key = hashlib.sha256(f"{relative}|{info.st_size}|{info.st_mtime_ns}".encode()).hexdigest()
    target = cache / f"{key}.jpg"
    if target.exists():
        os.utime(target)
        return target
    if key in _failed:
        return None
    cache.mkdir(parents=True, exist_ok=True)
    try:
        _make(source, target)
    except Exception as error:  # not a photo after all, damaged, or gone
        if key not in _failed:
            _failed.add(key)
            logger.warning("Photo %s can't be shown (%s)", relative, type(error).__name__)
        return None
    prune(cache)
    return target
