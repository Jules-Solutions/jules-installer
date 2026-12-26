"""Where the cache lies, and how a start opens it."""

import os
import shutil
import sqlite3
from contextlib import closing
from pathlib import Path

EARLIER = ".Life/cache/battlestation/jules-local.sqlite"  # in the vault


def resolve_cache_path() -> Path:
    named = os.environ.get("JULES_LOCAL_CACHE_PATH")
    return Path(named or Path(os.environ["LOCALAPPDATA"], "jules", "cache", "jules-local.sqlite")).resolve()


def open_cache(vault: str) -> sqlite3.Connection:
    path = resolve_cache_path()
    path.parent.mkdir(parents=True, exist_ok=True)
    earlier = Path(vault, EARLIER)
    if vault and earlier.exists() and not path.exists() and _ready(earlier):
        shutil.move(earlier, path)
    c = sqlite3.connect(path)
    c.execute("PRAGMA journal_mode = WAL")
    c.executescript(Path(__file__).with_name("schema.sql").read_text(encoding="utf-8"))
    return c


def _ready(f: Path) -> bool:
    """Whole, and open in no other program."""
    try:
        with closing(sqlite3.connect(f, timeout=2)) as c:
            if c.execute("PRAGMA integrity_check").fetchone()[0] != "ok":
                return False
            c.execute("PRAGMA wal_checkpoint(TRUNCATE)")
    except sqlite3.Error:
        return False
    wal = Path(f"{f}-wal")
    return not (wal.exists() and wal.stat().st_size)
