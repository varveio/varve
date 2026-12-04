# Prints everything at and under the folder $1, one line an entry, in the
# order of its names: what kind of entry it is, its name, and for a file
# the checksum and length of what it holds.
set -eu
cd "$1"
find . | LC_ALL=C sort | while IFS= read -r entry; do
	if [ -L "$entry" ]; then
		printf 'link %s -> %s\n' "$entry" "$(readlink "$entry")"
	elif [ -d "$entry" ]; then
		printf 'dir  %s\n' "$entry"
	elif [ -f "$entry" ]; then
		printf 'file %s %s\n' "$entry" "$(cksum <"$entry")"
	else
		printf 'other %s\n' "$entry"
	fi
done
