# Makes the program bin/$1 when the mount that holds this folder has more
# than 200000 files and folders. A managed inventory lists a whole
# Filesystem, which is that whole mount, and a scenario cannot wait for a
# large disk to be listed several times. find stops being read at that
# number, so the count itself is quick.
set -eu
mount=$(sh where.sh mount)
count=$(find "$mount" -xdev 2>/dev/null | head -n 200001 | wc -l)
if [ "$((count + 0))" -gt 200000 ]; then
	mkdir -p bin
	printf '#!/bin/sh\n' >"bin/$1"
	chmod +x "bin/$1"
	# Windows finds a program only by an extension such as .cmd.
	: >"bin/$1.cmd"
fi
