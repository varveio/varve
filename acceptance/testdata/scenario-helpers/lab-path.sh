# Prints where lab is inside its Filesystem, asking the system and not
# Varve: this folder as the system resolves it, less the mount point that df
# names for it, and then /lab. `varve storage add` records the whole mount,
# so this is the registered path of lab to the letter.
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
	echo "lab-path.sh: df names no mount point for $here" >&2
	exit 1
fi
case $here/ in
"${mount%/}"/*)
	inside=${here#"${mount%/}"}
	;;
*)
	# macOS shows a volume's folders at / as well as under its mount point.
	inside=$here
	;;
esac
inside=${inside#/}
printf '%s\n' "${inside:+$inside/}lab"
