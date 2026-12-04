# The tree every folder-refresh-* scenario starts from; each lists it in
# its opening comment.
set -eu
mkdir -p lab/reg/mid/f/sub lab/reg/mid/f-1
printf a >lab/top.txt
printf bb >lab/reg/x.txt
printf ccc >lab/reg/mid/f.txt
printf ddddd >lab/reg/mid/f-1/c.txt
printf eeee >lab/reg/mid/f/a.txt
printf ffffffff >lab/reg/mid/f/b.txt
head -c 16 /dev/zero >lab/reg/mid/f/sub/d.bin
i=0
while [ "$i" -lt 1050 ]; do
	: >"lab/reg/mid/f/e-$(printf %04d "$i")"
	i=$((i + 1))
done
