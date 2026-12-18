# Stands in for an S3 endpoint on this machine, so that a bucket is listed
# exactly as the scenario says and no network is used.
#
#   python3 provider.py PORT
#
# The bucket example-patterns holds the objects of KEPT, the bucket
# example-wide those of WIDE and the bucket example-plates those of
# PLATES, each with a size and a storage class: the sizes are numbers in
# an answer, and nothing of that size is kept anywhere. A request to list
# one of them is answered as S3 answers
# ListObjectsV2 or ListObjects: the keys after the one the request starts
# from, under the prefix it names, folded at its delimiter, no more than
# it asks for at a time. Every other request, and every request about
# another bucket, is refused with 403 AccessDenied, which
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
KEPT_BUCKET = "example-patterns"
WORDS = "amber basalt cedar delta ember fjord garnet harbor indigo juniper kelp lagoon maple nectar onyx pebble quartz reef sable tundra".split()
KEPT = {
    "README.md": (1200, "STANDARD"),
    "full_dump.tar": (300000000, "STANDARD"),
    "notes/todo.txt": (64, "STANDARD"),
    "runs/run-007/manifest.json": (320, "STANDARD"),
    "misc/top.txt": (50, "STANDARD"),
    "misc/docs/guide.pdf": (4000, "STANDARD"),
    "misc/docs/plan.txt": (900, "STANDARD"),
    "misc/img/cover.png": (2500, "STANDARD"),
    "misc/img/logo.svg": (720, "STANDARD"),
}
for run in range(1, 13):
    for step in range(1, 6):
        KEPT["runs/run-%03d/checkpoints/step-%05d.safetensors" % (run, step)] = (2000000 + run * 1000 + step, "STANDARD")
for shard in range(10):
    for part in range(4):
        KEPT["logs/shard-%02d/part-%04d.log.gz" % (shard, part)] = (50000 + shard * 100 + part, "STANDARD")
for number, word in enumerate(WORDS):
    KEPT["models/%s/weights.bin" % word] = (4096 + number, "STANDARD")
for page in range(1, 4):
    KEPT["misc/scans/page-%02d.tif" % page] = (30000 + page, "STANDARD")
for sample in range(3, 53, 7):
    for chrom in (11, 20, 22):
        KEPT["cohort/sample-%04d/sample-%04d.chrom%d.vcf.gz" % (sample, sample, chrom)] = (7000 + sample + chrom, "STANDARD")
WIDE_BUCKET = "example-wide"
WIDE = {
    "vault/keys.kdbx": (300, "STANDARD"),
    "vault/ledger.sqlite": (500, "STANDARD"),
    "vault/notes.txt": (100, "STANDARD"),
}
for number, word in enumerate(WORDS[:15]):
    count, size = (20, 1) if number < 12 else (6, 200)
    for part in range(count):
        WIDE["main/%s/%s-%04d.dat" % (word, word, part)] = (size, "STANDARD")
for part in range(4):
    WIDE["big/part-%04d.bin" % part] = (250, "STANDARD")
PLATES_BUCKET = "example-plates"
PLATES = {"README.md": (800, "STANDARD")}
for plate in range(15):
    for well in range(300):
        PLATES["scans/plate-%02d/well-%04d.tif" % (plate, well)] = (1000 + plate * 10 + well % 7, "STANDARD")
BUCKETS = {KEPT_BUCKET: KEPT, WIDE_BUCKET: WIDE, PLATES_BUCKET: PLATES}
# What a request to list in the older form may carry. Any other word in a
# request about the bucket asks for something else of it, which is refused.
LIST_WORDS = {"prefix", "delimiter", "marker", "max-keys", "encoding-type"}


def listing(bucket, query):
    """The body S3 gives a request to list one of the buckets."""
    objects = BUCKETS[bucket]
    second = query.get("list-type") == "2"
    prefix = query.get("prefix", "")
    delimiter = query.get("delimiter", "")
    after = query.get("continuation-token") or query.get("start-after", "") if second else query.get("marker", "")
    limit = min(int(query.get("max-keys") or 1000), 1000)

    rows, last, more = [], "", False
    for key in sorted(objects):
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
             "<Name>%s</Name><Prefix>%s</Prefix>" % (bucket, text(prefix)),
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
                "<StorageClass>%s</StorageClass></Contents>" % (text(name), objects[name][0], objects[name][1]))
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
        bucket = url.path.strip("/")
        about_bucket = self.command == "GET" and bucket in BUCKETS
        lists = about_bucket and (query.get("list-type") == "2" or set(query) <= LIST_WORDS)
        status, kind = (200, listing(bucket, query)) if lists else (403, REFUSAL)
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
