# Stands in for an S3 endpoint on this machine, so that a bucket is listed,
# refused or kept waiting exactly as the scenario says and no network is
# used.
#
#   python3 provider.py PORT
#
# The bucket example-shared holds the seven objects of KEPT. A request to
# list it is answered as S3 answers ListObjectsV2 or ListObjects: the keys
# after the one the request starts from, under the prefix it names, folded
# at its delimiter, and never more than PAGE of them at a time, so that
# every folder of the bucket takes several answers. Every other request,
# and every request about another bucket, is refused with 403
# AccessDenied, which no client tries again.
#
# Four files beside this script change what it does, each for as long as
# the file is there:
#
#   redirect    every request returns the bucket region us-east-1
#   refuse      every request is refused with 403 AccessDenied
#   hold        every request is kept waiting
#   hold-next   a request that carries on a listing, after its first
#               answer, is kept waiting
#
# A file `asked` is made as soon as a request has arrived, and a file
# `asked-next` as soon as one that carries on a listing has: the scenario
# waits for them, or looks for them, to know how far a read came. A
# client that has gone away by the time it would be answered is not an
# error here.
import http.server
import os
import signal
import sys
import time
import urllib.parse
from xml.sax.saxutils import escape

HERE = os.path.dirname(os.path.abspath(__file__))
REFUSAL = (
    b'<?xml version="1.0" encoding="UTF-8"?>\n'
    b"<Error><Code>AccessDenied</Code><Message>Access Denied</Message>"
    b"<RequestId>scenario</RequestId><HostId>scenario</HostId></Error>"
)
BUCKET = "example-shared"
PAGE = 2
KEPT = {
    "a/1.bin": 10,
    "a/2.bin": 20,
    "a/3.bin": 30,
    "a/4.bin": 40,
    "a/5.bin": 50,
    "a/sub/6.bin": 60,
    "b/7.bin": 70,
}
# What a request to list in the older form may carry. Any other word in a
# request about the bucket asks for something else of it, which is refused.
LIST_WORDS = {"prefix", "delimiter", "marker", "max-keys", "encoding-type"}
# What a request carries when it goes on from an earlier answer.
NEXT_WORDS = {"continuation-token", "start-after", "marker"}


def there(name):
    return os.path.exists(os.path.join(HERE, name))


def mark(name):
    open(os.path.join(HERE, name), "w").close()


def listing(query):
    """The body S3 gives a request to list example-shared."""
    second = query.get("list-type") == "2"
    prefix = query.get("prefix", "")
    delimiter = query.get("delimiter", "")
    after = query.get("continuation-token") or query.get("start-after", "") if second else query.get("marker", "")
    limit = min(int(query.get("max-keys") or 1000), PAGE)

    rows, last, more = [], "", False
    for key in sorted(KEPT):
        if not key.startswith(prefix):
            continue
        cut = key.find(delimiter, len(prefix)) if delimiter else -1
        name = key[: cut + len(delimiter)] if cut >= 0 else key
        row = (name, cut >= 0)
        if name <= after or (rows and rows[-1] == row):
            continue
        if len(rows) == limit:
            more = True
            break
        rows.append(row)
        last = name

    def text(value):
        return urllib.parse.quote(value, safe="/") if query.get("encoding-type") == "url" else escape(value)

    parts = ['<?xml version="1.0" encoding="UTF-8"?>\n',
             '<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">',
             "<Name>%s</Name><Prefix>%s</Prefix>" % (BUCKET, text(prefix)),
             "<MaxKeys>%d</MaxKeys><IsTruncated>%s</IsTruncated>" % (limit, "true" if more else "false")]
    if delimiter:
        parts.append("<Delimiter>%s</Delimiter>" % text(delimiter))
    if query.get("encoding-type") == "url":
        parts.append("<EncodingType>url</EncodingType>")
    if second:
        parts.append("<KeyCount>%d</KeyCount>" % len(rows))
        if more:
            parts.append("<NextContinuationToken>%s</NextContinuationToken>" % escape(last))
    elif more:
        parts.append("<NextMarker>%s</NextMarker>" % text(last))
    for name, folded in rows:
        if folded:
            parts.append("<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>" % text(name))
        else:
            parts.append(
                "<Contents><Key>%s</Key><LastModified>2026-11-20T10:00:00.000Z</LastModified>"
                "<ETag>&quot;9e107d9d372bb6826bd81d3542a419d6&quot;</ETag><Size>%d</Size>"
                "<StorageClass>STANDARD</StorageClass></Contents>" % (text(name), KEPT[name]))
    parts.append("</ListBucketResult>")
    return "".join(parts).encode()


class Provider(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def answer(self):
        length = int(self.headers.get("Content-Length") or 0)
        if length:
            self.rfile.read(length)

        url = urllib.parse.urlsplit(self.path)
        query = dict(urllib.parse.parse_qsl(url.query, keep_blank_values=True))
        goes_on = any(query.get(word) for word in NEXT_WORDS)
        mark("asked")
        if goes_on:
            mark("asked-next")
        while there("hold") or (goes_on and there("hold-next")):
            time.sleep(0.02)

        about_bucket = self.command == "GET" and url.path.strip("/") == BUCKET
        lists = about_bucket and (query.get("list-type") == "2" or set(query) <= LIST_WORDS)
        status, kind = (200, listing(query)) if lists and not there("refuse") else (403, REFUSAL)
        if there("redirect"):
            status, kind = 301, b"<Error><Code>PermanentRedirect</Code></Error>"
        body = b"" if self.command == "HEAD" else kind
        self.close_connection = True
        try:
            self.send_response(status)
            self.send_header("Content-Type", "application/xml")
            self.send_header("Content-Length", str(len(kind)))
            self.send_header("x-amz-request-id", "scenario")
            self.send_header("Connection", "close")
            if status == 301:
                self.send_header("x-amz-bucket-region", "us-east-1")
            self.end_headers()
            self.wfile.write(body)
        except OSError:
            pass

    do_GET = do_HEAD = do_POST = do_PUT = do_DELETE = answer

    def log_message(self, *args):
        pass


signal.signal(signal.SIGTERM, lambda *args: os._exit(0))
signal.signal(signal.SIGINT, lambda *args: os._exit(0))
server = http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Provider)
server.daemon_threads = True
server.serve_forever()
