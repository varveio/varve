# Switch the inventory in use

Choose which listing Varve reads for a storage, or clear the selection.

## Before you begin

Start with a storage that has at least two completed listings. Use its slug
in place of `work`. See [Inventories](../concepts/inventories.md).

For the example, use `jq` and a fresh [practice record](../concepts/record.md#example).

Start on a small disk. Varve lists the whole disk twice and saves the names
and sizes. Allow several minutes.

Use the default retention setting, `two`. Each new listing replaces the shared
selection and deletes older managed listings beyond that setting without asking.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve inventory create work
old=$(varve inventory list work --status completed -o json | jq -r '.items[0].id')
cp lab/runs/42/out.dat lab/runs/43/out.dat
varve inventory create work
```

## 1. Find the listing you want

List the completed inventories for this storage. The list reads the record.
The example uses `jq` to show the ID, status and selection for every match.

<!-- example: continue -->
```console
$ varve inventory list work --status completed --all -o json \
  | jq -r '.items[] | [.id, .status, .in_use] | @tsv'
inv_dc8qor84n2uhaik7cbi0	completed	true
inv_dc8qorenedqre8idt10g	completed	false
```

Copy the full ID of the listing you want and set `old` to that ID in your
shell. The example sets `old` to the first listing's ID during setup.
The row ending in `true` marks the current choice.

## 2. Put it in use

The switch changes which listing other readers see. Varve
reads the chosen listing and updates stored path measurements where it
can. Reading a listing kept at a cloud address can incur charges on the
account that hosts it.

<!-- example: continue -->
```console
$ varve inventory use "$old"
Using inv_dc8qorenedqre8idt10g for work
…
```

## Check it worked

Match the `Inventory` line for your storage to the ID you selected.

<!-- example: continue -->
```console
$ varve storage show work
…
Inventory:            inv_dc8qorenedqre8idt10g
…
```

### Clear the selection if you no longer need it

Clearing keeps the listing files. On your own disk with live listing on,
`ls`, `du` and `patterns` then read the disk. A Bucket with live listing on also answers these commands live.

Grouped `find` falls back to registered path measurements,
which can overlap.

<!-- example: continue -->
```console
$ varve storage edit work --no-inventory
Updated work
```

To restore the shared selection, run `varve inventory use "$old"`.

## Next

- [Compare two inventories](compare-inventories.md)
- [Change a storage's settings](change-storage-settings.md) to change retention.
