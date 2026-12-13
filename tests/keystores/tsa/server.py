#!/usr/bin/env python3
"""A time-stamping authority after RFC 3161 for the tests of the key log
anchor (tests/keystores/tsa.sh): the answers come from OpenSSL (openssl ts
-reply), this only carries them over HTTP (application/timestamp-query)."""
import http.server
import subprocess
import tempfile

class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        if self.headers.get("Content-Type") != "application/timestamp-query":
            self.send_error(415)
            return
        length = int(self.headers.get("Content-Length", "0"))
        if length <= 0 or length > 10000:
            self.send_error(400)
            return
        query = self.rfile.read(length)
        with tempfile.NamedTemporaryFile() as q, tempfile.NamedTemporaryFile() as r:
            q.write(query)
            q.flush()
            done = subprocess.run(["openssl", "ts", "-reply", "-config", "/tsa/tsa.cnf",
                                   "-queryfile", q.name, "-out", r.name], capture_output=True)
            if done.returncode != 0:
                self.send_error(500, done.stderr.decode(errors="replace")[:200])
                return
            body = open(r.name, "rb").read()
        self.send_response(200)
        self.send_header("Content-Type", "application/timestamp-reply")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass

http.server.ThreadingHTTPServer(("0.0.0.0", 8318), Handler).serve_forever()
