# Plays api.github.com and github.com for this throwaway machine: the release of the built files, as if it were out.
# standin.py <dist> <cert> <key> <the real release as JSON> <log>
import http.server
import json
import pathlib
import socketserver
import ssl
import sys

dist, cert, key, real, log = map(pathlib.Path, sys.argv[1:6])
release = json.dumps(json.loads(real.read_text(encoding="utf-8").replace("0.4.1", "0.4.2"))).encode()
FILES = "/Jules-Solutions/jules-installer/releases/download/v0.4.2/"


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = None
        if self.path == "/repos/Jules-Solutions/jules-installer/releases/latest":
            body = release
        elif self.path.startswith(FILES) and (dist / self.path[len(FILES):]).is_file():
            body = (dist / self.path[len(FILES):]).read_bytes()
        code = 200 if body else 404
        with log.open("a") as f:
            f.write(f"{code} {self.headers['Host']}{self.path}\n")
        self.send_response(code)
        self.send_header("Content-Length", str(len(body or b"")))
        self.end_headers()
        self.wfile.write(body or b"")

    def log_message(self, *args):
        pass


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True


server = Server(("127.0.0.1", 443), Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain(cert, key)
server.socket = context.wrap_socket(server.socket, server_side=True)
server.serve_forever()
