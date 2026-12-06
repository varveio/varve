# Makes the program bin/$1 when the path of this folder holds a character
# that a step would put in quotes: anything but letters, digits and
# _ @ % + = : , . / -
set -eu
LC_ALL=C
export LC_ALL
case $(pwd -P) in
*[!A-Za-z0-9_@%+=:,./-]*)
	mkdir -p bin
	printf '#!/bin/sh\n' >"bin/$1"
	chmod +x "bin/$1"
	# Windows finds a program only by an extension such as .cmd.
	: >"bin/$1.cmd"
	;;
esac
