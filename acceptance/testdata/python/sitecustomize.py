"""Loaded by every python3 a scenario starts: PYTHONPATH names this folder.

http.server asks for the host's full name when a server binds. On GitHub's
macOS runners that lookup of 127.0.0.1 takes 35 seconds, longer than a
scenario waits for its stand-in to listen. No stand-in uses the name.

Python before 3.15 writes a pipe in the Windows code page, which has no
character for the ≥ that Varve prints. Every scenario reads it as UTF-8.
"""

import http.server
import socketserver
import sys

for _stream in (sys.stdout, sys.stderr):
    if _stream is not None and hasattr(_stream, "reconfigure"):
        _stream.reconfigure(encoding="utf-8")


def _bind_without_name_lookup(server):
    socketserver.TCPServer.server_bind(server)
    server.server_name, server.server_port = server.server_address[:2]


http.server.HTTPServer.server_bind = _bind_without_name_lookup
