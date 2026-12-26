# Compares what varve printed straight after a folder refresh with what it
# printed after a fresh full inventory of the same tree, which is the
# oracle. It asks no Varve: it reads the JSON files the scenario saved.
#
#   refresh-oracle.sh same              each o/NAME.json against p/NAME.json
#   refresh-oracle.sh root FILES BYTES  the root of the Filesystem in p/
#                                       against before/, FILES files and
#                                       BYTES bytes more (either may be
#                                       negative)
#   refresh-oracle.sh fell-back TIME    the newest time of the folder that
#                                       holds the work directory, in the
#                                       root's listing in p/, was TIME in
#                                       before/ and is no longer
#
# p/ holds what was printed after the refresh, o/ the same commands after
# the full inventory, before/ the root before the change. A file is named
# PLACE-VIEW.json: PLACE is folder, reg (a registered parent), unreg (an
# unregistered parent) or root; VIEW is ls (ls --all), du, find (plain)
# or group (find --group-by owner). A command that failed saved its
# standard error, the error as JSON, under the same name.
#
# Two answers are the same when they are equal after the members that
# legitimately differ between two inventories are taken out: the
# inventory's ID and the times of a listing or an observation, where a
# figure came from (source), when a row was last written (updated_at), a
# request's ID, and the coverage and unread entries of the whole mount,
# which the whole mount decides. Every count, size, allocated size, kind,
# name and newest file time stays.
#
# The root of a Filesystem is the whole mount, which other programs change
# while a scenario runs, so the root is never compared with a later
# inventory. It is compared with the same inventory read before the
# change: the root's totals, the row of the folder that holds the work
# directory and the registered root move by exactly what the scenario
# changed, every other row of its listing and every other registered path
# outside lab stays as it was, and the registered paths in lab are as the
# oracle has them. The folder that holds the work directory is the first
# component of `where.sh inside`, so where.sh is beside this script.
set -eu

# Pass multiline jq programs by file so Windows command wrappers can read them.
cat >norm.jq <<'JQ'
def norm:
  walk(if type == "object" then
         del(.observed_at, .observed_from, .current_through, .row_observed_at, .inventory_id, .source, .updated_at,
             .newest_observed_at, .oldest_observed_at, .request_id,
             .listing_finished_at, .listing_started_at)
       else . end)
  | if type == "object" then
      del(.coverage, .unread_entries, .unread_entries_only, .warnings)
      | if has("listing") and (.listing | type) == "object"
        then .listing |= del(.coverage, .unread_entries_only)
        else . end
    else . end;
norm
JQ

# Keep the registered paths in lab from a du or find answer.
cat >ours.jq <<'JQ'
def mine: .path == $lab or (.path | startswith($lab + "/"));
if has("registered") then {registered: (.registered | map(select(mine)))}
else {items: (.items | map(select(mine)))} end
JQ

cat >group-count.jq <<'JQ'
$g[0].total == $f[0].total and ($f[0].items | length) == $f[0].total
JQ

cat >root-du.jq <<'JQ'
$a[0].subtree.file_count == $b[0].subtree.file_count + $files
and $a[0].subtree.size_bytes == $b[0].subtree.size_bytes + $bytes
JQ

cat >root-row.jq <<'JQ'
($b[0].items | map(select(.path == $top)) | .[0]) as $was
| ($a[0].items | map(select(.path == $top)) | .[0]) as $is
| $was != null and $is != null
and $is.kind == $was.kind
and $is.subtree.file_count == $was.subtree.file_count + $files
and $is.subtree.size_bytes == $was.subtree.size_bytes + $bytes
JQ

cat >root-group.jq <<'JQ'
def none($g): $g.groups.owner.values | map(select(.value == null)) | .[0] | {file_count, size_bytes};
none($a[0]) == none($b[0])
JQ

cat >root-find.jq <<'JQ'
def root($f): $f.items | map(select(.path == "")) | .[0].observation.subtree;
(root($b[0]) == null and root($a[0]) == null)
or (root($a[0]).file_count == root($b[0]).file_count + $files
    and root($a[0]).size_bytes == root($b[0]).size_bytes + $bytes)
JQ

cat >fell-back.jq <<'JQ'
($b[0].items | map(select(.path == $top)) | .[0].subtree.last_modified_at) as $was
| ($a[0].items | map(select(.path == $top)) | .[0].subtree.last_modified_at) as $is
| ($was | startswith($time)) and ($is | type) == "string" and ($is | startswith($time) | not)
JQ

# differ NAME A B: fails, saying what differs, when the normalized A and B
# are not equal.
differ() {
	jq -S -f norm.jq "$2" >"$2.norm"
	jq -S -f norm.jq "$3" >"$3.norm"
	if ! cmp -s "$2.norm" "$3.norm"; then
		echo "refresh-oracle: $1 differs from the oracle (- after the refresh, + after a full inventory):" >&2
		diff -u "$2.norm" "$3.norm" >&2 || true
		return 1
	fi
}

top() {
	sh where.sh inside | cut -d/ -f1
}

# lab is the scenario's folder lab as a path of the Filesystem.
lab() {
	inside=$(sh where.sh inside)
	if [ -n "$inside" ]; then
		printf '%s/lab\n' "$inside"
	else
		printf 'lab\n'
	fi
}

case $1 in
same)
	failed=0
	for want in o/*.json; do
		name=${want#o/}
		got=p/$name
		if [ ! -e "$got" ]; then
			echo "refresh-oracle: p/$name is missing" >&2
			failed=1
			continue
		fi
		case $name in
		root-du.json | root-find.json)
			# Of the registered paths under the root, those in lab are the
			# scenario's own; the root itself and Varve's own folders are
			# the whole mount's, and `root` compares them with before/.
			l=$(lab)
			jq --arg lab "$l" -f ours.jq "$got" >"p/$name.part"
			jq --arg lab "$l" -f ours.jq "$want" >"o/$name.part"
			differ "$name (the registered paths in lab)" "p/$name.part" "o/$name.part" || failed=1
			;;
		root-ls.json)
			# Compared with before/ by `root`.
			;;
		root-group.json)
			# The paths with no owner are the rest of the mount: compared
			# with before/ by `root`. The values set are the scenario's own.
			# total counts every registered path under the root, and the
			# oracle's own inventory adds one, its folder in the record:
			# so each answer's total is checked against the plain find of
			# the same moment, whose paths in lab are compared with the
			# oracle above and whose other paths with before/ by `root`.
			jq '.groups.owner.values |= map(select(.value != null)) | del(.total)' "$got" >p/root-group-values.part
			jq '.groups.owner.values |= map(select(.value != null)) | del(.total)' "$want" >o/root-group-values.part
			differ "$name (its values)" p/root-group-values.part o/root-group-values.part || failed=1
			for d in p o; do
				if ! jq -e -n --slurpfile g "$d/root-group.json" --slurpfile f "$d/root-find.json" -f group-count.jq >/dev/null; then
					echo "refresh-oracle: in $d/, the grouped root counts $(jq .total "$d/root-group.json") paths and the plain find of the root $(jq .total "$d/root-find.json"), with $(jq '.items | length' "$d/root-find.json") listed" >&2
					failed=1
				fi
			done
			;;
		*)
			differ "$name" "$got" "$want" || failed=1
			;;
		esac
	done
	exit $failed
	;;
root)
	files=$2
	bytes=$3
	t=$(top)
	failed=0

	if ! jq -e -n --slurpfile b before/root-du.json --slurpfile a p/root-du.json \
		--argjson files "$files" --argjson bytes "$bytes" -f root-du.jq >/dev/null; then
		echo "refresh-oracle: du of the root is not the root before the change with $files files and $bytes bytes more:" >&2
		jq -c '.subtree' before/root-du.json p/root-du.json >&2
		failed=1
	fi

	jq --arg top "$t" '.items | map(select(.path != $top))' before/root-ls.json >before/root-ls-others.part
	jq --arg top "$t" '.items | map(select(.path != $top))' p/root-ls.json >p/root-ls-others.part
	differ "root-ls.json (the rows the change is not under)" p/root-ls-others.part before/root-ls-others.part || failed=1
	if ! jq -e -n --slurpfile b before/root-ls.json --slurpfile a p/root-ls.json \
		--arg top "$t" --argjson files "$files" --argjson bytes "$bytes" -f root-row.jq >/dev/null; then
		echo "refresh-oracle: the root's row $t is not its row before the change with $files files and $bytes bytes more:" >&2
		jq -c --arg top "$t" '.items[] | select(.path == $top)' before/root-ls.json p/root-ls.json >&2
		failed=1
	fi

	if ! jq -e -n --slurpfile b before/root-group.json --slurpfile a p/root-group.json -f root-group.jq >/dev/null; then
		echo "refresh-oracle: the root's paths with no owner changed, and the scenario changed none of them:" >&2
		jq -c '.groups.owner.values[] | select(.value == null)' before/root-group.json p/root-group.json >&2
		failed=1
	fi

	# The registered paths that are not in lab: the root, registered as
	# a whole, moves by what changed; every other stays as it was.
	l=$(lab)
	others='.items | map(select(.path != "" and .path != $lab and (.path | startswith($lab + "/") | not)))'
	jq --arg lab "$l" "$others" before/root-find.json >before/root-find-others.part
	jq --arg lab "$l" "$others" p/root-find.json >p/root-find-others.part
	differ "root-find.json (the registered paths not in lab)" p/root-find-others.part before/root-find-others.part || failed=1
	if ! jq -e -n --slurpfile b before/root-find.json --slurpfile a p/root-find.json \
		--argjson files "$files" --argjson bytes "$bytes" -f root-find.jq >/dev/null; then
		echo "refresh-oracle: the registered root is not as it was before the change with $files files and $bytes bytes more:" >&2
		jq -c '.items[] | select(.path == "") | .observation.subtree' before/root-find.json p/root-find.json >&2
		failed=1
	fi
	exit $failed
	;;
fell-back)
	t=$(top)
	if ! jq -e -n --slurpfile b before/root-ls.json --slurpfile a p/root-ls.json \
		--arg top "$t" --arg time "$2" -f fell-back.jq >/dev/null; then
		echo "refresh-oracle: the newest time of the root's row $t did not fall back from $2:" >&2
		jq -c --arg top "$t" '.items[] | select(.path == $top) | .subtree' before/root-ls.json p/root-ls.json >&2
		exit 1
	fi
	;;
*)
	echo "refresh-oracle: no such question: $1" >&2
	exit 1
	;;
esac
