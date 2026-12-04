# Reads a list of inventories as varve printed it, and says for each, in
# the list's order, whether the folder its location names is there.
set -eu
jq -r '.items[].location' "$1" | while IFS= read -r location; do
	if [ -d "$location" ]; then
		echo present
	else
		echo gone
	fi
done
