# Stands in for an S3 endpoint on this machine that holds one bucket,
# example-lake, whose objects the scenario changes between commands, so
# that a bucket is listed exactly as the scenario says and no network is
# used.
#
#   python3 s3-bucket.py PORT FILE
#
# FILE holds the bucket's objects as JSON, read again for every request:
# an object whose members are the keys, each [SIZE, STORAGE_CLASS,
# LAST_MODIFIED] with LAST_MODIFIED as S3 writes it
# (2026-11-20T10:00:00.000Z). A scenario changes the bucket by writing
# FILE anew.
#
# A request to list the bucket is answered as S3 answers ListObjectsV2,
# in byte order of the keys, by prefix, start-after, continuation token
# and delimiter, at most three keys and common prefixes a page so that
# every listing takes several pages. HeadObject is answered for a key the
# bucket holds, and 404 for any other. Signatures are not checked; every
# other request is refused with 403 AccessDenied. The keys need no
# escaping in a URL, so a listing asked for encoding-type=url gives them
# as they are. A client that has gone away by the time it would be
# answered is not an error here.
import email.utils
import hashlib
import http.server
import json
import os
import signal
import sys
import urllib.parse
from datetime import datetime, timezone
from xml.sax.saxutils import escape

BUCKET = "example-lake"
PAGE = 3
REFUSAL = (
    b'<?xml version="1.0" encoding="UTF-8"?>\n'
    b"<Error><Code>AccessDenied</Code><Message>Access Denied</Message>"
    b"<RequestId>scenario</RequestId><HostId>scenario</HostId></Error>"
)


def objects():
    """The bucket's objects as FILE holds them now."""
    with open(sys.argv[2]) as held:
        return json.load(held)


def etag(key, value):
    """An entity tag that changes with what the object holds."""
    return hashlib.md5(("%s %r" % (key, value)).encode()).hexdigest()


def listing(query):
    """The body S3 gives a request to list the bucket: one page."""
    held = objects()
    prefix = query.get("prefix", "")
    delimiter = query.get("delimiter", "")
    after = query.get("start-after", "")
    token = query.get("continuation-token", "")
    if token:
        after = bytes.fromhex(token).decode()
    limit = PAGE
    if query.get("max-keys", "").isdigit() and 0 < int(query["max-keys"]) < limit:
        limit = int(query["max-keys"])

    contents, prefixes, count, last, truncated = [], [], 0, "", False
    for key in sorted(held, key=lambda k: k.encode()):
        if key.encode() <= after.encode() or not key.startswith(prefix):
            continue
        rolled = ""
        if delimiter:
            index = key.find(delimiter, len(prefix))
            if index >= 0:
                rolled = key[: index + len(delimiter)]
        if rolled and (rolled.encode() <= after.encode() or rolled == last):
            continue
        if count == limit:
            truncated = True
            break
        count += 1
        if rolled:
            last = rolled
            prefixes.append("<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>" % escape(rolled))
            continue
        last = key
        size, storage_class, modified = held[key]
        contents.append(
            "<Contents><Key>%s</Key><LastModified>%s</LastModified>"
            "<ETag>&quot;%s&quot;</ETag><Size>%d</Size><StorageClass>%s</StorageClass></Contents>"
            % (escape(key), modified, etag(key, held[key]), size, storage_class))

    parts = ['<?xml version="1.0" encoding="UTF-8"?>\n',
             '<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">',
             "<Name>%s</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><MaxKeys>%d</MaxKeys>"
             % (BUCKET, escape(prefix), count, limit)]
    if delimiter:
        parts.append("<Delimiter>%s</Delimiter>" % escape(delimiter))
    if query.get("encoding-type"):
        parts.append("<EncodingType>%s</EncodingType>" % escape(query["encoding-type"]))
    if query.get("start-after"):
        parts.append("<StartAfter>%s</StartAfter>" % escape(query["start-after"]))
    if token:
        parts.append("<ContinuationToken>%s</ContinuationToken>" % token)
    parts.append("<IsTruncated>%s</IsTruncated>" % ("true" if truncated else "false"))
    if truncated:
        parts.append("<NextContinuationToken>%s</NextContinuationToken>" % last.encode().hex())
    parts.extend(contents)
    parts.extend(prefixes)
    parts.append("</ListBucketResult>")
    return "".join(parts).encode()


class Provider(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def send(self, status, body, headers):
        self.close_connection = True
        try:
            self.send_response(status)
            for name, value in headers:
                self.send_header(name, value)
            self.send_header("x-amz-request-id", "scenario")
            self.send_header("Connection", "close")
            self.end_headers()
            if self.command != "HEAD":
                self.wfile.write(body)
        except OSError:
            pass

    def answer(self):
        length = int(self.headers.get("Content-Length") or 0)
        if length:
            self.rfile.read(length)

        url = urllib.parse.urlsplit(self.path)
        query = dict(urllib.parse.parse_qsl(url.query, keep_blank_values=True))
        path = urllib.parse.unquote(url.path)
        if self.command == "HEAD" and path.startswith("/%s/" % BUCKET):
            key = path[len(BUCKET) + 2:]
            held = objects()
            if key not in held:
                self.send(404, b"", [("Content-Length", "0")])
                return
            size, storage_class, modified = held[key]
            stamp = datetime.strptime(modified, "%Y-%m-%dT%H:%M:%S.%fZ").replace(tzinfo=timezone.utc)
            headers = [("Content-Length", str(size)),
                       ("Last-Modified", email.utils.format_datetime(stamp, usegmt=True)),
                       ("ETag", '"%s"' % etag(key, held[key]))]
            if storage_class != "STANDARD":
                headers.append(("x-amz-storage-class", storage_class))
            self.send(200, b"", headers)
            return
        if self.command == "GET" and path.strip("/") == BUCKET and query.get("list-type") == "2":
            body = listing(query)
            self.send(200, body, [("Content-Type", "application/xml"), ("Content-Length", str(len(body)))])
            return
        self.send(403, REFUSAL, [("Content-Type", "application/xml"), ("Content-Length", str(len(REFUSAL)))])

    do_GET = do_HEAD = do_POST = do_PUT = do_DELETE = answer

    def log_message(self, *args):
        pass


signal.signal(signal.SIGTERM, lambda *args: os._exit(0))
signal.signal(signal.SIGINT, lambda *args: os._exit(0))
server = http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Provider)
server.daemon_threads = True
server.serve_forever()
