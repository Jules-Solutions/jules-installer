"""The configuration: the environment first, then the files."""

import os
import tomllib
from pathlib import Path
from types import SimpleNamespace


def _file() -> dict:
    if own := os.environ.get("JULES_CONFIG_DIR", "").strip():
        places = [Path(own, "jules-local.toml")]
    else:
        base = Path.home() / ".config"
        places = [base / "jules" / "jules-local.toml", base / "devcli" / "config.toml"]
    for p in places:
        if p.exists():
            return tomllib.loads(p.read_text(encoding="utf-8"))
    return {}


def _env(*names: str) -> str | None:
    return next((v for n in names if (v := os.environ.get(n, "").strip())), None)


def _key(from_file: str) -> str:
    """The first place that holds a key answers, also with one that no request can carry; that one counts as none."""
    from . import key_store, secrets_cache

    key = (
        _env("JULES_API_KEY", "DEVCLI_API_KEY")
        or key_store.platform_key_lookup()[0]
        or secrets_cache.load("JULES_API_KEY")
        or from_file
    )
    return key if key.isascii() and key.isprintable() and " " not in key else ""


def load_config() -> SimpleNamespace:
    f = _file()
    return SimpleNamespace(
        api_key=_key(f.get("auth", {}).get("api_key", "")),
        api_url=_env("JULES_API_URL", "DEVCLI_API_URL") or f.get("auth", {}).get("api_url", ""),
        vault=_env("JULES_VAULT_ROOT", "DEVCLI_VAULT_PATH") or f.get("local", {}).get("vault_path", ""),
    )
