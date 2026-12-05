# Total sizes by owner

Total sizes by the owner tags you set, including the bytes with no owner tag.

## Before you begin

Start with a folder or prefix where you have recorded owners. Use its path
in place of `./lab` and its tag key in place of `owner`. To assign an owner,
see [Tag a path](tag-a-path.md).

The example gives run 42 to Dana and run 43 to Lee. The folder `lab`
has no owner tag. Choose a small disk you can list in full and start a
[practice record](../concepts/record.md#example) in an empty folder on it.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve tag ./lab/runs/42 owner=dana
varve tag ./lab/runs/43 owner=lee
```

Without an inventory, grouped totals use stored measurements and can overlap.
Create an inventory to count each file once when grouping by your tag. Listing can take minutes.

Anyone who can read the inventory can see names and
sizes from the whole disk, including folders outside `lab`. By default,
Varve keeps the new listing and the one it replaced. It deletes the other
whole-storage listings it made that have ended.

<!-- example: continue -->
```sh
varve inventory create work
```

## 1. Group the paths by owner

Group the folder's registered paths by `owner`. Missing measurements can
leave a total incomplete.

Varve prints up to 100 values per key by default. Raise `--group-limit`
to see more.

<!-- example: continue -->
```console
$ varve find ./lab --group-by owner --group-sort files
Inventory as of 2026-12-03 17:52 UTC · 0s ago
KEY    VALUE  PATHS  FILES     SIZE
owner  dana       1      1  4.0 KiB
owner  lee        1      0      0 B
owner  —          1      0      0 B
```

`PATHS` counts the registered paths for each value. `FILES` and `SIZE`
give the corresponding file count and size. The `—` under `VALUE` marks
the paths with no owner tag.

`--group-sort files` puts the largest file count first.
[Sorting and limit options](../reference/cli/find.md)

## Check it worked

Dana's row should have one file and Lee's should have zero. Add `-o wide`
to see the count of paths under `UNREFRESHED` for each value. For the
marks under `FILES` and `SIZE`, see [Size and space on disk](../concepts/sizes.md).

For the overlap warning and how Varve divides a total, see [Tags](../concepts/tags.md).

## Group sizes by tag on your own disk

To separate dependencies from source files, use your checkouts folder in
place of `./code`. This example uses the [disk from the README](../../README.md#your-own-disk).
If you already added the disk, skip this command and use its name in place of `home`.

<!-- example: seed=disk -->
```sh
varve storage add ./code --slug home
```

Create an inventory to count each file once. It saves names and sizes
from the whole disk and can take minutes. To keep every listing, run
`varve storage edit home --inventory-retention all` before creating one.
See [what the default retention setting deletes](list-a-storage.md#2-start-the-listing-and-wait).

<!-- example: continue -->
```sh
varve inventory create home
```

Tag the folder as source. The shell's `find` stops at each outermost
`node_modules` directory and sets its `kind` tag. Files underneath
inherit that value.

<!-- example: continue -->
```sh
varve tag ./code kind=source
find ./code -type d -name node_modules -prune -exec varve tag {} kind=node_modules \;
```

<!-- example: continue -->
```console
$ varve find ./code --group-by kind
Inventory as of 2026-12-03 08:42 UTC · 0s ago
KEY   VALUE         PATHS  FILES      SIZE
kind  node_modules      3      3  28.0 KiB
kind  source            1      3  14.0 KiB
```

Here dependencies account for 28 KiB and source files for 14 KiB.
Together they match the 42.0 KiB in the README's `SIZE` column.
To tag checkouts by Git remote, see [Set tags from another tool](tag-from-another-tool.md).

## Next

- [Refresh a path](refresh-a-path.md)
- [Break down a bucket's cost](break-down-a-cost.md)
