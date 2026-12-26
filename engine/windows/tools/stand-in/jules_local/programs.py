"""`jules` and `jules-local-mcp`."""

import json
import os
import sys
import urllib.error
import urllib.request
from contextlib import closing

from . import VERSION
from .cache.db import open_cache
from .config import load_config

HELD = "__dead__"


def jules() -> int:
    match sys.argv[1:]:
        case ["--version"]:
            print(f"jules-local {VERSION}")
            return 0
        case ["cache", "queue", "revive", number]:
            with closing(open_cache(load_config().vault)) as c, c:
                n = c.execute("UPDATE write_back_queue SET last_error = NULL WHERE id = ?", (int(number),)).rowcount
            print(f"revived: {n}")
            return 0
    print("jules --version | jules cache queue revive <id>", file=sys.stderr)
    return 2


def _send(cfg, method: str, path: str) -> bool:
    req = urllib.request.Request(cfg.api_url + path, data=b"{}", method=method, headers={"X-API-Key": cfg.api_key})
    try:
        with urllib.request.urlopen(req, timeout=3):
            return True
    except (urllib.error.URLError, OSError):
        return False


def _start(cfg, c) -> None:
    """With a key, a start announces itself and sends what waits."""
    if not cfg.api_key or not _send(cfg, "POST", "/api/peers/heartbeat") or os.environ.get("JULES_LOCAL_WRITEBACK") == "0":
        return
    for n, method, endpoint in c.execute(
        "SELECT id, method, endpoint FROM write_back_queue WHERE last_error IS NOT ? ORDER BY id", (HELD,)
    ).fetchall():
        if _send(cfg, method, endpoint):
            c.execute("DELETE FROM write_back_queue WHERE id = ?", (n,))
    c.commit()


def server() -> int:
    cfg = load_config()
    with closing(open_cache(cfg.vault)) as c:
        _start(cfg, c)
        for line in sys.stdin:
            msg = json.loads(line)
            if msg.get("method") == "initialize":
                res = {
                    "protocolVersion": "2025-06-18",
                    "capabilities": {"tools": {}},
                    "serverInfo": {"name": "jules-local", "version": VERSION},
                }
            elif msg.get("method") == "tools/list":
                res = {"tools": [{"name": "file_manage", "inputSchema": {"type": "object"}}]}
            else:
                continue
            print(json.dumps({"jsonrpc": "2.0", "id": msg["id"], "result": res}), flush=True)
    return 0
