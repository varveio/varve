"""Loaded by every python3 a scenario starts: PYTHONPATH names this folder.

http.server asks for the host's full name when a server binds. On GitHub's
macOS runners that lookup of 127.0.0.1 takes 35 seconds, longer than a
scenario waits for its stand-in to listen. No stand-in uses the name.
"""

import http.server
import socketserver


def _bind_without_name_lookup(server):
    socketserver.TCPServer.server_bind(server)
    server.server_name, server.server_port = server.server_address[:2]


http.server.HTTPServer.server_bind = _bind_without_name_lookup
