# Builds the tree that the du-filesystem scenarios measure, in this folder:
#
#   lab/data/top.txt           7 B
#   lab/data/small/a.txt       6 B
#   lab/data/small/c.txt       5 B
#   lab/data/big/b.bin         3 MiB
#   lab/data/big/deep/d.bin    1 MiB
#   lab/data/many/f1 … f1200   1,200 empty files
#   lab/hollow/                an empty folder
#
# So lab/data holds 1,205 files of 4,194,322 bytes.
set -eu
mkdir -p lab/data/big/deep lab/data/many lab/data/small lab/hollow
printf 'direct\n' >lab/data/top.txt
printf 'alpha\n' >lab/data/small/a.txt
printf 'beta\n' >lab/data/small/c.txt
head -c 3145728 /dev/zero >lab/data/big/b.bin
head -c 1048576 /dev/zero >lab/data/big/deep/d.bin
number=1
while [ "$number" -le 1200 ]; do
	: >"lab/data/many/f$number"
	number=$((number + 1))
done
sync
