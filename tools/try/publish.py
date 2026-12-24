# Plays GitHub's API for GoReleaser on this machine alone, and keeps what it would have published.
# publish.py serve <port> <folder>          records the release and the files that are sent
# publish.py judge <folder> <real v0.4.1>   says what the release would be, and writes release.json for standin.py
import hashlib
import http.server
import json
import pathlib
import socketserver
import sys
import urllib.parse


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def answer(self, code, value):
        body = json.dumps(value).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def handle_one(self):
        folder = self.server.folder
        url = urllib.parse.urlparse(self.path)
        raw = b""
        if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
            while n := int(self.rfile.readline().strip() or b"0", 16):
                raw += self.rfile.read(n)
                self.rfile.readline()
            self.rfile.readline()
        else:
            raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        with (folder / "requests.txt").open("a") as f:
            f.write(f"{self.command} {self.path}\n")
        kept = folder / "sent.json"
        release = json.loads(kept.read_text()) if kept.exists() else {}
        if url.path.endswith("/rate_limit"):
            core = {"limit": 5000, "remaining": 5000, "reset": 4000000000}
            return self.answer(200, {"resources": {"core": core}, "rate": core})
        if url.path.endswith("/assets") and self.command == "POST":
            name = urllib.parse.parse_qs(url.query)["name"][0]
            (folder / "assets").mkdir(exist_ok=True)
            (folder / "assets" / name).write_bytes(raw)
            return self.answer(201, {"id": len(list((folder / "assets").iterdir())), "name": name, "state": "uploaded"})
        if url.path.endswith("/releases") and self.command == "POST" or "/releases/" in url.path and self.command == "PATCH":
            release.update(json.loads(raw))
            kept.write_text(json.dumps(release))
            return self.answer(201 if self.command == "POST" else 200, {**release, "id": 1, "html_url": "http://localhost/release"})
        if url.path.endswith("/releases"):
            return self.answer(200, [])
        if "/releases/" in url.path:
            return self.answer(404, {"message": "Not Found"})
        return self.answer(200, {"id": 1, "default_branch": "main"})

    do_GET = do_POST = do_PATCH = do_DELETE = do_PUT = handle_one

    def log_message(self, *args):
        pass


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


if sys.argv[1] == "serve":
    server = Server(("127.0.0.1", int(sys.argv[2])), Handler)
    server.folder = pathlib.Path(sys.argv[3])
    server.folder.mkdir(exist_ok=True)
    server.serve_forever()

folder, real = pathlib.Path(sys.argv[2]), json.loads(pathlib.Path(sys.argv[3]).read_text(encoding="utf-8"))
sent = json.loads((folder / "sent.json").read_text())
print((folder / "requests.txt").read_text())
print(json.dumps(sent, indent=1))
bad = 0


def check(what, ok):
    global bad
    bad += not ok
    print("ok  " if ok else "FAIL", what)


have = {p.name: p for p in (folder / "assets").iterdir()}
check("the tag is v0.4.2", sent["tag_name"] == "v0.4.2")
check(f"the whole text of the release is {sent['body']!r}", sent["body"].strip() == "Repairs for Windows. Please update.")
check("it is out, not a draft, not a pre-release", not sent.get("draft") and not sent.get("prerelease"))
check(f"it does not ask to stay behind as an older one (make_latest: {sent.get('make_latest', 'not sent, as for v0.4.1')})", str(sent.get("make_latest", "true")).lower() == "true")
check("the same files as v0.4.1", sorted(have) == sorted(a["name"].replace("0.4.1", "0.4.2") for a in real["assets"]))
sums = dict(reversed(line.split()) for line in have["checksums.txt"].read_text().splitlines())
check("the sums fit", len(sums) == len(have) - 1 and all(hashlib.sha256(have[n].read_bytes()).hexdigest() == s for n, s in sums.items()))
base = "https://github.com/Jules-Solutions/jules-installer/releases"
release = {
    "tag_name": sent["tag_name"],
    "name": sent["name"],
    "body": sent["body"],
    "draft": False,
    "prerelease": False,
    "html_url": f"{base}/tag/{sent['tag_name']}",
    "assets": [
        {"id": i, "name": n, "size": have[n].stat().st_size, "browser_download_url": f"{base}/download/{sent['tag_name']}/{n}"}
        for i, n in enumerate(sorted(have), 1)
    ],
}
missing = set(release) - set(real) | set(release["assets"][0]) - set(real["assets"][0])
check(f"every field played here is one GitHub's answer has {missing or ''}", not missing)
(folder / "release.json").write_text(json.dumps(release), encoding="utf-8")
sys.exit(bool(bad))
