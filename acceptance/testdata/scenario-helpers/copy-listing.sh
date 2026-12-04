# Copies the folder of the one inventory kept under $1/inventories to $2:
# inventories, a folder named by the storage's ID, and in it the folder
# named by the inventory's ID.
set -eu
count=0
found=
for folder in "$1"/inventories/*/*; do
	[ -d "$folder" ] || continue
	count=$((count + 1))
	found=$folder
done
if [ "$count" -ne 1 ]; then
	echo "copy-listing.sh: expected one inventory folder under $1/inventories, found $count" >&2
	exit 1
fi
cp -R "$found" "$2"
