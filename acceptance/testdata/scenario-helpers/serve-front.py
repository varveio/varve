# Stands between the command line and a varve serve on this machine, to show
# what a command asked of it.
#
#   python3 front.py PORT SERVER-PORT
#
# Each request goes on to the server, and its answer comes back. The file
# `requests` beside this script gets a line for each, "METHOD ROUTE", with
# STORAGE in the place of a storage's ID, INVENTORY in that of an inventory's,
# HANDLE in that of a drop-off's and no query. While the file `lose-commit` is there, the server's answer to a
# commitInventory is thrown away and the connection closed. The file is then
# removed.
import http.client
import http.server
import os
import re
import signal
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
SERVER = "127.0.0.1:" + sys.argv[2]
LOSE = os.path.join(HERE, "lose-commit")


class Front(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def forward(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        route = re.sub(r"/(fs|bk)_[0-9a-v]{20}", "/STORAGE", self.path.split("?")[0])
        route = re.sub(r"/inv_[0-9a-v]{20}", "/INVENTORY", route)
        route = re.sub(r"/drop-offs/[^/]+", "/drop-offs/HANDLE", route)
        with open(os.path.join(HERE, "requests"), "a", encoding="utf-8", newline="\n") as requests:
            requests.write(f"{self.command} {route}\n")
        headers = {name: value for name, value in self.headers.items() if name.lower() not in ("host", "expect", "connection")}
        server = http.client.HTTPConnection(SERVER)
        server.request(self.command, self.path, body, headers)
        answer = server.getresponse()
        content = answer.read()
        server.close()
        self.close_connection = True
        if route.endswith("/inventories/commit") and os.path.exists(LOSE):
            os.remove(LOSE)
            return
        self.send_response(answer.status)
        for name, value in answer.getheaders():
            if name.lower() not in ("content-length", "transfer-encoding", "connection", "date", "server"):
                self.send_header(name, value)
        self.send_header("Content-Length", str(len(content)))
        self.send_header("Connection", "close")
        self.end_headers()
        self.wfile.write(content)

    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = forward

    def log_message(self, *args):
        pass


signal.signal(signal.SIGINT, lambda *_: os._exit(0))
http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Front).serve_forever()
