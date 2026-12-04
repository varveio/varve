# Prints the bytes on disk of $1 and everything under it. GNU du reports
# bytes directly. BSD du (macOS) accepts -B1 without failing but still
# reports 512-byte blocks, so GNU du is told apart by --version.
set -eu
if du --version >/dev/null 2>&1; then
	bytes=$(du -s -B1 "$1")
	printf '%s\n' "${bytes%%[!0-9]*}"
else
	blocks=$(BLOCKSIZE=512 du -s "$1")
	printf '%s\n' "$((${blocks%%[!0-9]*} * 512))"
fi
