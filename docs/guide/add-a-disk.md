# Add a disk

Add a disk to your record by naming a folder on it.

## Before you begin

Choose an existing folder on the disk you want to add. To try the example,
start in an empty folder on that disk with a [practice record](../concepts/record.md#example).
Create two run folders and a small file.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
```

To name the machine before adding your first disk, substitute your chosen
name for `devbox`. This replaces any earlier name.

<!-- example: continue -->
```console
$ varve machine edit --slug devbox
Updated devbox
…
```

For how the machine owns the disk, see [Storage](../concepts/storage.md#machines).

## 1. Find the mount

This lists the mounted disks and records nothing. The default view omits hidden mounts.

<!-- example: continue -->
```console
$ varve machine mounts
PATH  KIND  TYPE  SIZE  FREE  ADD  STORAGE
…
stderr> …
```

Find the mount in `PATH`. In `ADD`, Varve marks candidates with `add`.
If the disk is missing from the table, use `--all` to see hidden mounts.

## 2. Add the disk

Substitute your folder for `lab`. On a Mac boot disk, choose a folder on
the Data volume, such as `/Users`.

Varve records the disk and registers the folder you name. For the first
measurement, see [Registered paths](../concepts/registered-paths.md).

<!-- example: continue -->
```console
$ varve storage add lab --slug work
Added Filesystem work
…
Machine:              devbox (this machine)
…
```

For the exact add rules, see [Adding storage](../../api/v1/spec/cli/commands/storage-add.md).

## Check it worked

Check the machine in the add receipt, then ask for the size of the folder you added.
With live listing on and no inventory in use, `du` walks that folder and saves nothing.

<!-- example: continue -->
```console
$ varve du ./lab -d 0
Listed live at … UTC
PATH        FILES  ON DISK
work:…/lab      1  …
```

The `work:` address identifies the disk. The count includes the file under run 42.

## Next

- [See sizes by folder](see-sizes.md)
- [List a whole storage](list-a-storage.md) for repeated or offline reads
- [Mark a disk](mark-a-disk.md)
