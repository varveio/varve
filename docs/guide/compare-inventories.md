# Compare two inventories

Save the same folder's contents from two listings and compare them with `diff`.

## Before you begin

Have `jq` and two completed inventories that cover the same folder. Start
with the newer one in use. Find their IDs with
`varve inventory list STORAGE --status completed` and assign them to `old`
and `new` in your shell. With retention set to `latest`, Varve deletes the previous managed
listing when it finishes a new whole-storage listing and puts it in use. To
compare future runs, set retention to `two` before the next pair.
[Change a storage's settings](change-storage-settings.md).

For the example, start in an empty folder on a small disk with the default
retention of two.

Allow several minutes for two listings of every name and size on the disk.
Between listings, the example replaces its own `out.dat` with a larger file.
The second listing changes the shared selection and deletes managed listings
beyond retention without asking.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve inventory create work
old=$(varve inventory list work --status completed -o json | jq -r '.items[0].id')
head -c 8192 /dev/zero > lab/runs/42/out.dat
varve inventory create work
new=$(varve inventory list work --status completed -o json | jq -r '.items[0].id')
```

## 1. Save both listings of the folder

Wait for any listing in progress. Ask other users to hold off on listing
or switching while you compare.

- The block creates a new private `reports` folder and stops if that name exists.
- Other readers see the older listing during the switch. Reading a remote listing can bill the account that hosts it.
- If the older read fails, the block tries to restore the newer selection. After an interruption, switch back with `varve inventory use "$new"`.

<!-- example: continue -->
```sh
(
set -eu
umask 077
mkdir reports
varve ls ./lab/runs/42 --all -o json > reports/new.json
varve inventory use "$old"
if ! varve ls ./lab/runs/42 --all -o json > reports/old.json; then
  varve inventory use "$new"
  exit 1
fi
varve inventory use "$new"
)
```

## 2. Compare the rows

Keep each name, kind and size in a sorted text file. Each command refuses to overwrite
its output file.

<!-- example: continue -->
```console
$ (set -C; jq -r '[.items[] | [(.raw_key // .display_name), .kind, (.subtree // .entry).size_bytes]] | sort[] | @tsv' reports/old.json > reports/old.tsv)
$ (set -C; jq -r '[.items[] | [(.raw_key // .display_name), .kind, (.subtree // .entry).size_bytes]] | sort[] | @tsv' reports/new.json > reports/new.tsv)
```

## Check it worked

Compare the saved rows without changing either file. `diff` returns 1
when it finds a difference.

<!-- example: continue exit=1 -->
```console
$ diff reports/old.tsv reports/new.tsv
1c1
< out.dat	file	4096
---
> out.dat	file	8192
```

Both listings contain `out.dat`. The newer one records 8,192 bytes.

Check the record to confirm the newer inventory is back in use.

<!-- example: continue -->
```console
$ varve storage show work -o json | jq --arg id "$new" '.inventory_id == $id'
true
```

## Next

[Summary reference](../reference/cli/summary.md) describes the layouts of the names in one listing.
