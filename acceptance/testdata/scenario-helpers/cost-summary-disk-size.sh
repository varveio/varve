# Prints the space on disk of $1 and everything under it, folders
# included, as du counts it, in the form `varve du` prints a size and
# escaped to stand in a pattern: `8\.0 KiB`, `0 B`.
set -eu
export BLOCKSIZE=512
bytes() {
	du -s "$1" | awk '{printf "%.0f\n", $1 * 512}'
}
bytes "$1" | awk '$1 < 1024 {print $1 " B"; next}
	{n=$1/1024; u="KiB"; if (n >= 1023.95) {n/=1024; u="MiB"}
	 printf "%.1f %s\n", n, u}' | sed 's/\./\\./'
