# token.sh
# Prints the path of the token file that `varve serve --read-only --listen`
# made for its listener: the one serve-token-* in the temporary folder, where
# Windows keeps it, or in a folder of it, beside the default Unix socket.
# Varve writes the file before it binds the port, so once `waitfor tcp`
# connects it is there. A shell glob, not find, which on Windows can be
# another program. On Windows sh spells the file /d/tmp/serve-token-1 and
# Varve reads D:\tmp\serve-token-1, which is what cygpath -w prints; only
# the sh of Windows has cygpath.
set -eu
found=
for file in "$TMPDIR"/serve-token-* "$TMPDIR"/*/serve-token-*; do
	[ -f "$file" ] || continue
	if [ -n "$found" ]; then
		echo "want one serve-token-* under $TMPDIR, found $found and $file" >&2
		exit 1
	fi
	found=$file
done
if [ -z "$found" ]; then
	echo "want one serve-token-* under $TMPDIR, found none" >&2
	exit 1
fi
if command -v cygpath >/dev/null 2>&1; then
	cygpath -w "$found"
else
	printf '%s\n' "$found"
fi
