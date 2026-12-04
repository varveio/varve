#!/bin/sh
# gen.sh regenerates the swath datasets in this directory and the
# expectations next to them.
#
# The datasets are produced by swath at SWATH_COMMIT: swath-replay serves
# a key list (written below) on its S3 and Cloud Storage routes, and
# `swath list` lists it into s3-objects/ and gcs-objects/;
# `swath list` also lists a small local tree, built below, into
# local-entries/ (every stat column) and local-names/ (`--metadata names`).
# The expectations (*.expected.json) are derived from the written parts by
# DuckDB, which is not part of the Go test gate.
#
# Local fixtures use a fixed source URI and disk capacity. The tests
# replace the URI with the root they register. The manifests record when
# Swath lists, measures disk capacity and publishes. Local file timestamps
# also change the Parquet parts, their checksums and the derived expectations.
#
# Usage: SWATH_DIR=/path/to/swath/checkout ./gen.sh
# Requires: git, go, duckdb, jq.
set -eu

SWATH_COMMIT=288e2435a31516ab5042e9589378af930c99b2cf
# DuckDB renders a timestamp in the session's time zone; the expectations
# are in UTC.
TZ=UTC
export TZ
here=$(cd "$(dirname "$0")" && pwd)
: "${SWATH_DIR:?set SWATH_DIR to a swath checkout at $SWATH_COMMIT}"
if [ "$(git -C "$SWATH_DIR" rev-parse HEAD)" != "$SWATH_COMMIT" ]; then
	echo "gen.sh: $SWATH_DIR is not at $SWATH_COMMIT" >&2
	exit 1
fi

work=$(mktemp -d)
replay=
cleanup() {
	if [ -n "$replay" ]; then kill "$replay" 2>/dev/null || true; fi
	rm -rf "$work"
}
trap cleanup EXIT

# The checkout's go.work uses its own reader and objfile modules, so the
# binaries are built from the checkout rather than with `go run @version`.
(cd "$SWATH_DIR" && CGO_ENABLED=0 go build -o "$work/" ./cmd/swath ./cmd/swath-replay)

# Key list columns: key, size, last_modified_us, etag, storage_class.
# Times are whole milliseconds, as the S3 route lists them. bulk/ spans
# more than one 1,024-row page and the cut between the two parts.
modified=1767225600000000
{
	printf 'a\t1\t%s\t%%22etag-a%%22\tSTANDARD\n' "$modified"
	printf 'a/\t0\t%s\t%%22etag-dir%%22\tSTANDARD\n' "$modified"
	printf 'a/b\t10\t%s\t%%22etag-ab%%22\tSTANDARD_IA\n' "$((modified + 1000))"
	printf 'a/b0\t100\t%s\t%%22etag-ab0%%22\tSTANDARD\n' "$((modified + 2000))"
	printf 'a/c/d\t5\t%s\t%%22etag-acd%%22\tSTANDARD\n' "$((modified + 3000))"
	printf 'ab/x\t1000\t%s\t%%22etag-abx%%22\tGLACIER\n' "$((modified + 4000))"
	i=0
	while [ "$i" -lt 1100 ]; do
		printf 'bulk/%05d\t%d\t%s\t%%22etag-bulk%%22\tSTANDARD\n' "$i" "$((i + 1))" "$((modified + i * 1000))"
		i=$((i + 1))
	done
	printf 'deep/one/two/file.txt\t7\t%s\t%%22etag-deep%%22\tSTANDARD\n' "$modified"
	printf 'nulls/no-metadata\t3\t\\N\t\\N\t\\N\n'
	printf 'z\t9\t%s\t%%22etag-z%%22\tSTANDARD\n' "$((modified + 5000))"
} > "$work/keys.tsv"

# s3-nul-key: a Bucket listing in which one key holds a NUL (%00), which
# swath writes and varve's import refuses.
{
	printf 'a/x\t1\t%s\t%%22e1%%22\tSTANDARD\n' "$modified"
	printf 'a/%%00b\t2\t%s\t%%22e2%%22\tSTANDARD\n' "$modified"
	printf 'z\t3\t%s\t%%22e3%%22\tSTANDARD\n' "$modified"
} > "$work/nul-key.tsv"

# The local tree: files, nested directories, an empty one, a symlink, names
# that are not UTF-8 (a file and a directory), and a FIFO.
tree="$work/tree"
mkdir -p "$tree/dir/nested" "$tree/empty" "$tree/$(printf 'bad\376dir')"
printf hello > "$tree/a.txt"
printf 0123456789 > "$tree/dir/b.txt"
head -c 100 /dev/zero > "$tree/dir/nested/c.bin"
ln -s dir/b.txt "$tree/link"
printf abc > "$tree/$(printf 'bad\377name.txt')"
printf xy > "$tree/$(printf 'bad\376dir')/inner.txt"
mkfifo "$tree/fifo"
printf 123456789 > "$tree/z.txt"

# serve starts swath-replay on key list $3 for bucket $1 and protocols $2,
# passing any further arguments on, and sets endpoint once it is listening.
serve() {
	bucket=$1 protocols=$2 keys=$3
	shift 3
	"$work/swath-replay" serve --fixture "$work/$keys" --bucket "$bucket" --protocols "$protocols" \
		"$@" --host 127.0.0.1 --port 0 2> "$work/replay.log" &
	replay=$!
	endpoint=
	tries=0
	while [ -z "$endpoint" ]; do
		tries=$((tries + 1))
		if [ "$tries" -gt 100 ]; then
			cat "$work/replay.log" >&2
			exit 1
		fi
		sleep 0.1
		endpoint=$(sed -n 's/^swath_replay endpoint=\([^ ]*\) .*/\1/p' "$work/replay.log")
	done
}

stop() {
	kill "$replay"
	wait "$replay" 2>/dev/null || true
	replay=
}

rm -rf "$here/s3-objects" "$here/gcs-objects" "$here/local-entries" "$here/local-names" "$here/s3-nul-key"

serve fixture-bucket s3 keys.tsv
"$work/swath" list s3://fixture-bucket --endpoint-url "$endpoint" --anonymous \
	--part-max-rows 1050 --part-interval 0 -o "$here/s3-objects"
stop

serve fixture-bucket s3 nul-key.tsv
"$work/swath" list s3://fixture-bucket --endpoint-url "$endpoint" --anonymous \
	--part-interval 0 -o "$here/s3-nul-key"
stop

serve fixture-gcs gcs keys.tsv
"$work/swath" list gs://fixture-gcs --endpoint-url "$endpoint/storage/v1/" --anonymous \
	--part-interval 0 -o "$here/gcs-objects"
stop

"$work/swath" list "$tree" --part-max-rows 5 --part-interval 0 -o "$here/local-entries"
"$work/swath" list "$tree" --metadata names --part-max-rows 5 --part-interval 0 -o "$here/local-names"

for dataset in local-entries local-names; do
	manifest="$here/$dataset/manifest.json"
	jq '.extensions.swath |= (
		.source.uri = "/fixture/tree" |
		.filesystem.total_bytes = 1073741824 |
		.filesystem.free_bytes = 536870912 |
		.filesystem.available_bytes = 268435456
	)' "$manifest" > "$work/local-manifest.json"
	mv "$work/local-manifest.json" "$manifest"
done

# The listing leaves its lock directory, run report and an object store's
# cut file; the dataset is the manifest and data/.
for dataset in s3-objects gcs-objects local-entries local-names s3-nul-key; do
	rm -rf "$here/$dataset/.swath" "$here/$dataset/run.json" "$here/$dataset/cuts.txt"
done

# expect writes $1.expected.json from the parts of dataset $1: the row and
# byte totals, every row outside bulk/, and the count and byte sum under
# each prefix the tests list.
expect() {
	duckdb -json -c "
		CREATE TABLE objects AS SELECT key, size, last_modified, etag, storage_class
		FROM read_parquet('$here/$1/data/*.parquet');
		SELECT
			(SELECT count(*) FROM objects) AS rows,
			(SELECT sum(size)::BIGINT FROM objects) AS bytes,
			(SELECT list({key: key, size: size, last_modified: strftime(last_modified, '%Y-%m-%dT%H:%M:%S.%fZ'), etag: etag, storage_class: storage_class} ORDER BY key)
				FROM objects WHERE NOT starts_with(key, 'bulk/')) AS objects,
			(SELECT list({prefix: prefix, count: count, bytes: bytes} ORDER BY prefix) FROM (
				SELECT p.prefix, count(o.key) AS count, coalesce(sum(o.size), 0)::BIGINT AS bytes
				FROM (VALUES (''), ('a/'), ('a/c/'), ('ab/'), ('bulk/'), ('deep/'), ('nulls/'), ('missing/')) p(prefix)
				LEFT JOIN objects o ON starts_with(o.key, p.prefix)
				GROUP BY p.prefix)) AS prefixes;
	" | sed -e '1s/^\[//' -e '$s/\]$//' > "$here/$1.expected.json"
}

expect s3-objects
expect gcs-objects

# expect_local writes $1.expected.json from the parts of local dataset $1:
# every entry (keys and link targets base64, as they need not be UTF-8) and,
# under each prefix the tests total, the entries, their summed size (null
# when an entry has no size) and the newest modification time (null when an
# entry has none). An entry's size is its allocated_bytes, the space it takes
# on disk, which is what varve reports for a Filesystem.
expect_local() {
	duckdb -json -c "
		CREATE TABLE entries AS SELECT key, kind, allocated_bytes AS size, last_modified, link_target
		FROM read_parquet('$here/$1/data/*.parquet');
		SELECT
			(SELECT list({key: to_base64(key), kind: kind, size: size,
				last_modified: strftime(last_modified AT TIME ZONE 'UTC', '%Y-%m-%dT%H:%M:%S.%fZ'),
				link_target: to_base64(link_target)} ORDER BY key) FROM entries) AS entries,
			(SELECT list({prefix: to_base64(prefix), count: count, bytes: bytes, newest: newest} ORDER BY prefix) FROM (
				SELECT p.prefix, count(e.key) AS count,
					CASE WHEN count(e.key) = count(e.size) THEN coalesce(sum(e.size), 0)::BIGINT END AS bytes,
					CASE WHEN count(e.key) = count(e.last_modified)
						THEN strftime(max(e.last_modified) AT TIME ZONE 'UTC', '%Y-%m-%dT%H:%M:%S.%fZ') END AS newest
				FROM (VALUES (''::BLOB), ('dir/'::BLOB), ('dir/nested/'::BLOB), ('empty/'::BLOB), ('bad\\xFEdir/'::BLOB), ('missing/'::BLOB)) p(prefix)
				LEFT JOIN entries e ON starts_with(hex(e.key), hex(p.prefix))
				GROUP BY p.prefix)) AS prefixes;
	" | sed -e '1s/^\[//' -e '$s/\]$//' > "$here/$1.expected.json"
}

expect_local local-entries
expect_local local-names
