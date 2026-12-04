# Stands in for an S3 endpoint on this machine, so that a bucket is listed
# exactly as the scenario says and no network is used.
#
#   python3 provider.py PORT
#
# The bucket example-kept holds the objects of KEPT, each with a size and
# a storage class: the sizes are numbers in an answer, and nothing of
# that size is kept anywhere. A request to list the bucket is answered as
# S3 answers ListObjectsV2 or ListObjects: the keys after the one the
# request starts from, under the prefix it names, folded at its delimiter,
# no more than it asks for at a time. Every other request, and every
# request about another bucket, is refused with 403 AccessDenied, which
# no client tries again. A file `asked` is made as soon as a request has
# arrived: the scenario removes it and looks for it again to know that a
# command read no storage. A client that has gone away by the time it
# would be answered is not an error here.
import http.server
import os
import signal
import sys
import urllib.parse
from xml.sax.saxutils import escape

HERE = os.path.dirname(os.path.abspath(__file__))
REFUSAL = (
    b'<?xml version="1.0" encoding="UTF-8"?>\n'
    b"<Error><Code>AccessDenied</Code><Message>Access Denied</Message>"
    b"<RequestId>scenario</RequestId><HostId>scenario</HostId></Error>"
)
KEPT_BUCKET = "example-kept"
GIB = 1 << 30
KEPT = {
    "README": (100, "STANDARD"),
    "atlas/2026/big.bin": (52000 * GIB, "STANDARD"),
    "atlas/drafts/d1.txt": (10 * GIB, "STANDARD"),
    "cold/2019.tar": (290000 * GIB, "GLACIER_IR"),
    "empty/zero": (0, "STANDARD"),
    "mix/a.bin": (100 * GIB, "STANDARD"),
    "mix/odd/b.dat": (3 * GIB, "OUTPOSTS"),
}
for number in range(1500):
    KEPT["logs/%04d.log" % number] = (1024, "STANDARD")
# What a request to list in the older form may carry. Any other word in a
# request about the bucket asks for something else of it, which is refused.
LIST_WORDS = {"prefix", "delimiter", "marker", "max-keys", "encoding-type"}


def listing(query):
    """The body S3 gives a request to list example-kept."""
    second = query.get("list-type") == "2"
    prefix = query.get("prefix", "")
    delimiter = query.get("delimiter", "")
    after = query.get("continuation-token") or query.get("start-after", "") if second else query.get("marker", "")
    limit = min(int(query.get("max-keys") or 1000), 1000)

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
             "<Name>%s</Name><Prefix>%s</Prefix>" % (KEPT_BUCKET, text(prefix)),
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
                "<StorageClass>%s</StorageClass></Contents>" % (text(name), KEPT[name][0], KEPT[name][1]))
    parts.append("</ListBucketResult>")
    return "".join(parts).encode()


class Provider(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def answer(self):
        length = int(self.headers.get("Content-Length") or 0)
        if length:
            self.rfile.read(length)

        open(os.path.join(HERE, "asked"), "w").close()
        url = urllib.parse.urlsplit(self.path)
        query = dict(urllib.parse.parse_qsl(url.query, keep_blank_values=True))
        about_bucket = self.command == "GET" and url.path.strip("/") == KEPT_BUCKET
        lists = about_bucket and (query.get("list-type") == "2" or set(query) <= LIST_WORDS)
        status, kind = (200, listing(query)) if lists else (403, REFUSAL)
        body = b"" if self.command == "HEAD" else kind
        self.close_connection = True
        try:
            self.send_response(status)
            self.send_header("Content-Type", "application/xml")
            self.send_header("Content-Length", str(len(kind)))
            self.send_header("x-amz-request-id", "scenario")
            self.send_header("Connection", "close")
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
