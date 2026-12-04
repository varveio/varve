# Builds the part of the tree that a file in this archive cannot hold.
set -eu
mkdir -p lab/data/sub
head -c 5000 /dev/zero >lab/data/sub/b.bin
# Space on disk is compared with du below. A disk may put off giving a new
# file its blocks until it writes the file out; this has it done now.
sync
