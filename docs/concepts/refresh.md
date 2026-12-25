# Refresh

A refresh measures a path and the registered paths under it. Varve keeps
the result of each read as an observation on the path it measured. The
observation tells you what Varve found, when it read it and how much it
could read.

## How it works

For the source of a refresh below the root, see [The source of a figure](source-of-a-figure.md).

A truncated observation counts what Varve read. It leaves out folders
Varve could not open and entries beyond a time or entry limit.

The path's `Coverage` line shows whether the read was full or truncated.
When Varve has counts of what it skipped, such as entries it lacked
permission to read, `Exclusions` reports them.

An incomplete read can also leave a path's previous observation in place.
If it found nothing at the path, it cannot tell that the path is gone.
A complete read can mark a path `absent`. See the
[refresh reference](../reference/cli/refresh.md).

### When the inventory also changes

A complete live refresh of a folder or key prefix can write its new
entries into the inventory in use when the server reads the storage. The `Refreshable` line of
`varve inventory show ID` says whether that inventory takes them. A listing
kept `in place`, or of a single folder, does not. A refresh made on a client
(a disk of another machine, or a Bucket whose reader is `client`) records
observations only and does not update the inventory in use.

Such a write can also update the figures above the folder or prefix. Everyone
reading the inventory then sees the updated entries under the same inventory ID.

On eligible storage, a refresh can update the listing for a folder you have
yet to register. The folder stays unregistered.

Such a refresh also saves a read that could not open some entries, such as
folders the operating system keeps private. The listing records where each
unread entry lies, so only the folders that hold one become lower bounds
when they are read from the inventory. When there are too many to record,
it records only how many, and every folder in that range is a lower bound.
The command prints one note with the count and the reason, and exits 0.
It never names the unread folders. Add `--require-full` to save nothing
unless the read is complete.

A cap on the read leaves the inventory alone, even when the read finishes
before the cap. The rules for what Varve can write into a listing are in
the [refresh operation rules](../../api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes).

## Example

On a small disk, a listing captures run 42 before its job produces any
output. The listing saves every file name on the disk for other readers
of the record. Allow several minutes on a larger disk.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42
varve storage add lab --slug work
varve register ./lab/runs/42
varve inventory create work
```

A job now writes its result. Refreshing the run replaces its old
measurement and adds the new file to the listing other readers use.

<!-- example: continue -->
```console
$ head -c 4096 /dev/zero > lab/runs/42/out.dat
$ varve refresh ./lab/runs/42 -o json | jq -c '.registration.observation | {source, inventory_id, files: .subtree.file_count}'
{"source":"live","inventory_id":"inv_dc8qorenedqre8idt10g","files":1}
```

## What it does not do

Varve keeps one observation per registered path. A refresh keeps no history
of earlier figures. It leaves your descriptions and tags in place. It
saves file names or object keys only when it writes into an inventory.

## Related

- [Refresh a path](../guide/refresh-a-path.md)
- [Size and space on disk](sizes.md)
