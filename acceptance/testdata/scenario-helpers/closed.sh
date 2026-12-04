# Makes the program bin/$1 when a mode does not close a folder to this
# user: it opens one of mode 000, as root does. The scenario could then
# make no listing that leaves a folder out.
set -eu
mkdir mode-probe
chmod 000 mode-probe
if ls mode-probe >/dev/null 2>&1; then
	mkdir -p bin
	printf '#!/bin/sh\n' >"bin/$1"
	chmod +x "bin/$1"
fi
chmod 755 mode-probe
rmdir mode-probe
