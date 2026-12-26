"""The credential cache."""

import json
from pathlib import Path


def _path() -> Path:
    return Path.home() / ".config" / "jules" / "credential-cache.json"


def store(name: str, value: str) -> None:
    _path().parent.mkdir(parents=True, exist_ok=True)
    _path().write_text(json.dumps({name: value}), encoding="utf-8")


def load(name: str) -> str | None:
    return json.loads(_path().read_text(encoding="utf-8")).get(name) if _path().exists() else None
