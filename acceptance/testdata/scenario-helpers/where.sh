# Says where the suite's folder is, asking the system and not Varve.
#
#   where.sh mount          the mount point that df names for this folder,
#                           to the letter
#   where.sh inside         the way from that mount point to this folder;
#                           empty when this folder is the mount point
#   where.sh native-mount   the same mount point in native path syntax
#   where.sh mount-uri-path the mount path as it goes in a file:// URI,
#                           before percent-encoding
#   where.sh here           this folder as the system resolves it
#   where.sh uri            the file:// URI of this folder
#   where.sh marker NAME    makes the program bin/NAME when the top of that
#                           mount holds a .varveio-fs of any kind, including
#                           a symbolic link that leads nowhere
#
# `varve storage add` records the whole mount, so a folder NAME beside this
# script is the registered path "inside/NAME" of that Filesystem.
#
# A row of df -P is the device, three numbers, the capacity and the mount
# point. The mount point is everything after the first capacity column,
# whole: its own name may hold spaces, or a number and a % sign.
set -eu
here=$(pwd -P)
mount=$(df -P "$here" | awk '
	{ row = $0 }
	END {
		if (match(row, / +(-|[0-9]+) +(-|[0-9]+) +(-|-?[0-9]+) +(-|[0-9]+%) +/))
			print substr(row, RSTART + RLENGTH)
	}')
if [ -z "$mount" ]; then
	echo "where.sh: df names no mount point for $here" >&2
	exit 1
fi

# On Windows sh spells a folder /d/lab and the system spells it D:\lab,
# which is what cygpath prints. Only the sh of Windows has cygpath, so
# everywhere else a path is printed as sh spells it.
spelled() {
	if command -v cygpath >/dev/null 2>&1; then
		cygpath "$@"
	else
		printf '%s\n' "$2"
	fi
}

case $1 in
mount)
	printf '%s\n' "$mount"
	;;
native-mount)
	spelled -w "$mount"
	;;
mount-uri-path)
	mount=$(spelled -m "$mount")
	printf '/%s\n' "${mount#/}"
	;;
here)
	spelled -w "$here"
	;;
uri)
	# A drive's path follows a third slash: file:///D:/lab.
	here=$(spelled -m "$here")
	printf 'file://%s\n' "/${here#/}"
	;;
inside)
	case $here/ in
	"${mount%/}"/*)
		inside=${here#"${mount%/}"}
		;;
	*)
		# macOS shows a volume's folders at / as well as under its mount point.
		inside=$here
		;;
	esac
	printf '%s\n' "${inside#/}"
	;;
marker)
	if [ -e "$mount/.varveio-fs" ] || [ -L "$mount/.varveio-fs" ]; then
		mkdir -p bin
		printf '#!/bin/sh\n' >"bin/$2"
		chmod +x "bin/$2"
		# Windows finds a program only by an extension such as .cmd.
		: >"bin/$2.cmd"
	fi
	;;
*)
	echo "where.sh: no such question: $1" >&2
	exit 1
	;;
esac
