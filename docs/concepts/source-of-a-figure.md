# The source of a figure

Varve can show the last measurement of a registered path, a figure from
a saved listing, or what storage holds now. The source explains why two
commands can give different figures for the same folder and which figures
you can get with the storage out of reach.

## How it works

A path's stored measurement describes one read. `show` names its source
and time on the `Path measured` line. `REFRESHED` in a path list gives the
age of that measurement.

`Inventory as of` dates the listing behind a size report. Grouped `find` prints that line when every displayed value
comes from one inventory at the same time. For a Bucket, the date on
the cost line in `show` comes from the listing used for the estimate. See the
[show reference](../reference/cli/show.md).

| Commands | What they read |
| --- | --- |
| `paths`, `show` (except the Bucket cost), `find` without grouping, `search`, `status` | The record |
| Plain `du`, `ls`, `patterns` with an inventory in use | The selected listing |
| Plain `du`, `ls`, `patterns` without an inventory in use | A Bucket or a reachable disk of the server's machine with live listing on. Otherwise the command stops. |
| `find --group-by` | The inventory in use, for a Bucket through the stored totals an inventory analysis made of it, or stored path measurements for storage with no inventory in use |
| `ls --live` | One level of a reachable local disk or Bucket with live listing on |
| `du --live`, `patterns --live` | A reachable local disk or Bucket with live listing on, even with an inventory in use |
| Plain `refresh` of a registered path below the root | A local disk or Bucket with live listing on, otherwise the inventory in use |

`Listed live at` gives the time the read ended. Live `du` walks the folder once. For a Bucket, it prices the objects read
using the same rates as an inventory read.
Live `patterns` lists the folder into temporary files and removes them after the read.

An inventory read can succeed while a disk is unplugged or a bucket is
unreachable, as long as Varve can still reach the listing. For a listing
stored in the cloud, Varve needs a connection to the listing's location.
A client of a remote server also needs to reach that server.

You can add a Bucket offline. Varve writes the address to the record.
Creating an inventory of that Bucket requires reaching the provider.
See the [storage add reference](../reference/cli/storage-add.md).

Live listing starts on for new Filesystems and Buckets. A live Bucket read can incur
provider charges. See [Change a storage's settings](../guide/change-storage-settings.md).

For source selection and live reads, see [The inventory first, and live by name](../../api/v1/spec/cli/the-inventory-first-and-live-by-name.md).

## Example

On the example disk, Varve saves names and sizes from the whole disk. The
read can take minutes. Run 43 is created and registered after the listing.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve inventory create work
mkdir lab/runs/43
cp lab/runs/42/out.dat lab/runs/43/out.dat
varve register ./lab/runs/43
```

The size report uses the inventory. Its answer leaves out the later
measurement of run 43.

<!-- example: continue -->
```console
$ varve du ./lab/runs -d 1 --sort files
Inventory as of 2026-12-03 17:52 UTC · 0s ago
PATH           FILES  ON DISK
work:…/lab/runs    1  …
42                 1  …
stderr> note: 1 registered path here was measured after this inventory (43); it does not have its newer figure
stderr>   for the newer figure: varve show work:…/lab/runs/43
stderr>   to list work again: varve inventory create work
```

The note points to `show`, which reads the stored measurement of run 43.
See the [du reference](../reference/cli/du.md).

## What it does not do

When Varve cannot open the inventory in use, plain `du`, `ls` and `patterns` stop.
A live `ls` shows one level without folder totals. With live listing on, use `du --live` for current totals on a local disk or [supported Bucket](../guide/see-sizes.md#buckets-you-can-read-live).
See the [ls reference](../reference/cli/ls.md).

For what a refresh records, see [Refresh](refresh.md).

## Related

- [Inventories](inventories.md)
- [Browse a folder](../guide/browse-a-folder.md)
