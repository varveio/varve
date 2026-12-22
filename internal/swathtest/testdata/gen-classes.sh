#!/bin/sh
# gen-classes.sh regenerates s3-classes, an S3 listing whose objects span
# storage classes with and without a per-object minimum, for the cost
# estimate of browsing (inventory_cost_test.go).
#
# swath-replay at SWATH_COMMIT serves the key list below on its S3 route,
# and `swath list` lists it into s3-classes/. Its expectations are written
# in the test, from the key list.
#
# Usage: SWATH_DIR=/path/to/a/swath/clone ./gen-classes.sh
# Requires: git, go.
set -eu

SWATH_COMMIT=c471c7cc3578
here=$(cd "$(dirname "$0")" && pwd)
: "${SWATH_DIR:?set SWATH_DIR to a swath clone that has $SWATH_COMMIT}"

work=$(mktemp -d)
replay=
cleanup() {
	if [ -n "$replay" ]; then kill "$replay" 2>/dev/null || true; fi
	rm -rf "$work"
}
trap cleanup EXIT

# The commit's go.work uses its own reader and objfile modules, so the
# binaries are built from its tree.
mkdir "$work/src"
git -C "$SWATH_DIR" archive "$SWATH_COMMIT" | tar -x -C "$work/src"
(cd "$work/src" && CGO_ENABLED=0 go build -o "$work/" ./cmd/swath ./cmd/swath-replay)

# Key list columns: key, size, last_modified_us, etag, storage_class.
# STANDARD_IA and ONEZONE_IA bill each object as at least 128 KiB: ia/
# holds objects below, exactly at and above it, and one two levels down;
# keep/ is also an object; tiny is one at the top level.
modified=1767225600000000
{
	printf 'ia/exact\t131072\t%s\t%%22e1%%22\tSTANDARD_IA\n' "$modified"
	printf 'ia/large\t200000\t%s\t%%22e2%%22\tSTANDARD_IA\n' "$modified"
	printf 'ia/nested/deeper/x\t10\t%s\t%%22e3%%22\tSTANDARD_IA\n' "$modified"
	printf 'ia/nested/y\t500\t%s\t%%22e4%%22\tSTANDARD\n' "$modified"
	printf 'ia/small\t1000\t%s\t%%22e5%%22\tSTANDARD_IA\n' "$modified"
	printf 'keep/\t0\t%s\t%%22e6%%22\tSTANDARD_IA\n' "$modified"
	printf 'keep/z\t10\t%s\t%%22e7%%22\tSTANDARD\n' "$modified"
	printf 'mixed/a\t1000\t%s\t%%22e8%%22\tGLACIER\n' "$modified"
	printf 'mixed/b\t3\t%s\t%%22e9%%22\t\\N\n' "$modified"
	printf 'mixed/c\t50\t%s\t%%22e10%%22\tONEZONE_IA\n' "$modified"
	printf 'tiny\t5\t%s\t%%22e11%%22\tSTANDARD_IA\n' "$modified"
	printf 'top.txt\t2000\t%s\t%%22e12%%22\tSTANDARD\n' "$modified"
} > "$work/keys.tsv"

"$work/swath-replay" serve --fixture "$work/keys.tsv" --bucket fixture-bucket --protocols s3 \
	--host 127.0.0.1 --port 0 2> "$work/replay.log" &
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

rm -rf "$here/s3-classes"
"$work/swath" list s3://fixture-bucket --endpoint-url "$endpoint" --anonymous \
	--part-interval 0 -o "$here/s3-classes"

# The listing leaves its lock directory, run report and cut file; the
# dataset is the manifest and data/.
rm -rf "$here/s3-classes/.swath" "$here/s3-classes/run.json" "$here/s3-classes/cuts.txt"
