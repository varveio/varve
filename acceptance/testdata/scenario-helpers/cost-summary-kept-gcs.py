# Stands in for a provider on this machine, so that a bucket is listed
# exactly as the scenario says and no network is used. It answers in two
# forms at one port: as the JSON API of Google Cloud Storage under
# /storage/v1/, and as an S3 endpoint everywhere else.
#
#   python3 provider.py PORT
#
# The bucket example-kept holds the objects of KEPT, each with a size and
# a storage class: the sizes are numbers in an answer, and nothing of
# that size is kept anywhere. To a request in GCS's form the buckets
# example-east and example-unplaced hold the same objects. A request to
# list a bucket is
# answered as GCS answers objects.list, or as S3 answers ListObjectsV2 or
# ListObjects:
# the names after the one the request starts from, under the prefix it
# names, folded at its delimiter, no more than it asks for at a time.
# Every other request, and every request about another bucket, is refused
# with 403, as AccessDenied or as GCS's forbidden, which no client tries
# again. A file `asked` is made as soon as a request has arrived: the
# scenario removes it and looks for it again to know that a command read
# no storage. A client that has gone away by the time it would be
# answered is not an error here.
import http.server
import json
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
GCS_REFUSAL = json.dumps({"error": {"code": 403, "message": "Access denied.", "errors": [
    {"message": "Access denied.", "domain": "global", "reason": "forbidden"}]}}).encode()
GCS_API = "/storage/v1/"
KEPT_BUCKET = "example-kept"
GCS_BUCKETS = (KEPT_BUCKET, "example-east", "example-unplaced")
GIB = 1 << 30
KEPT = {
    "README": (100, "STANDARD"),
    "atlas/2026/big.bin": (52000 * GIB, "STANDARD"),
    "atlas/drafts/d1.txt": (10 * GIB, "STANDARD"),
    "cold/2019.tar": (290000 * GIB, "ARCHIVE"),
    "empty/zero": (0, "STANDARD"),
    "mix/a.bin": (100 * GIB, "STANDARD"),
    "mix/odd/b.dat": (3 * GIB, "REGIONAL"),
}
for number in range(1500):
    KEPT["logs/%04d.log" % number] = (1024, "STANDARD")
# What a request to list in S3's older form may carry, and what one to
# list in GCS's form may. Any other word in a request about the bucket
# asks for something else of it, which is refused.
LIST_WORDS = {"prefix", "delimiter", "marker", "max-keys", "encoding-type"}
GCS_LIST_WORDS = {"prefix", "delimiter", "startOffset", "endOffset", "pageToken", "maxResults",
                  "projection", "alt", "prettyPrint"}


def page(prefix, delimiter, after, limit, first="", end=""):
    """One page of example-kept: its rows, each a name and whether it is
    a prefix that names were folded into, and whether more follow. The
    names are those from first up to and not including end, when given."""
    rows, more = [], False
    for key in sorted(KEPT):
        if not key.startswith(prefix) or key < first or (end and key >= end):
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
    return rows, more


def listing(query, native_classes):
    """The body S3 gives a request to list example-kept."""
    second = query.get("list-type") == "2"
    prefix = query.get("prefix", "")
    delimiter = query.get("delimiter", "")
    after = query.get("continuation-token") or query.get("start-after", "") if second else query.get("marker", "")
    limit = min(int(query.get("max-keys") or 1000), 1000)
    rows, more = page(prefix, delimiter, after, limit)
    last = rows[-1][0] if rows else ""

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
            size, storage_class = KEPT[name]
            if native_classes:
                storage_class = {"ARCHIVE": "GLACIER_IR", "REGIONAL": "OUTPOSTS"}.get(storage_class, storage_class)
            parts.append(
                "<Contents><Key>%s</Key><LastModified>2026-11-20T10:00:00.000Z</LastModified>"
                "<ETag>&quot;9e107d9d372bb6826bd81d3542a419d6&quot;</ETag><Size>%d</Size>"
                "<StorageClass>%s</StorageClass></Contents>" % (text(name), size, storage_class))
    parts.append("</ListBucketResult>")
    return "".join(parts).encode()


def gcs_listing(bucket, query):
    """The body GCS gives a request to list bucket, which holds the
    objects of KEPT. The token of the next page is the last name of this
    one."""
    limit = min(int(query.get("maxResults") or 1000), 1000)
    rows, more = page(query.get("prefix", ""), query.get("delimiter", ""), query.get("pageToken", ""), limit,
                      query.get("startOffset", ""), query.get("endOffset", ""))

    answer = {"kind": "storage#objects"}
    if more:
        answer["nextPageToken"] = rows[-1][0]
    items = [{"kind": "storage#object", "id": "%s/%s/1795168800000000" % (bucket, name),
              "name": name, "bucket": bucket,
              "generation": "1795168800000000", "metageneration": "1",
              "storageClass": KEPT[name][1], "size": str(KEPT[name][0]),
              "timeCreated": "2026-11-20T10:00:00.000Z", "updated": "2026-11-20T10:00:00.000Z",
              "etag": "CIDA5OeW4pMDEAE="}
             for name, folded in rows if not folded]
    if items:
        answer["items"] = items
    prefixes = [name for name, folded in rows if folded]
    if prefixes:
        answer["prefixes"] = prefixes
    return json.dumps(answer).encode()


class Provider(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def answer(self):
        length = int(self.headers.get("Content-Length") or 0)
        if length:
            self.rfile.read(length)

        open(os.path.join(HERE, "asked"), "w").close()
        url = urllib.parse.urlsplit(self.path)
        query = dict(urllib.parse.parse_qsl(url.query, keep_blank_values=True))
        if url.path.startswith(GCS_API):
            form = "application/json; charset=UTF-8"
            bucket = url.path[len(GCS_API + "b/"):-len("/o")]
            lists = (self.command == "GET" and url.path == GCS_API + "b/" + bucket + "/o"
                     and bucket in GCS_BUCKETS and set(query) <= GCS_LIST_WORDS)
            status, kind = (200, gcs_listing(bucket, query)) if lists else (403, GCS_REFUSAL)
        else:
            form = "application/xml"
            about_bucket = self.command == "GET" and url.path.strip("/") == KEPT_BUCKET
            lists = about_bucket and (query.get("list-type") == "2" or set(query) <= LIST_WORDS)
            status, kind = (200, listing(query, len(sys.argv) > 2)) if lists else (403, REFUSAL)
        body = b"" if self.command == "HEAD" else kind
        self.close_connection = True
        try:
            self.send_response(status)
            self.send_header("Content-Type", form)
            self.send_header("Content-Length", str(len(kind)))
            if form == "application/xml":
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
