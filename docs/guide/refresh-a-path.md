# Refresh a path

Measure a registered path again and check which registered paths under it
have gone.

## Before you begin

Start with a registered folder or prefix and have `jq` ready for the final
check. Use your address in place of `./lab/runs/42`. For a new path, see
[Register a path](register-a-path.md).

If you plan to cap a Bucket refresh, enable live listing first. See
[Change a storage's settings](change-storage-settings.md).

For the example, start in an empty folder on a disk you want to add. The setup
writes one file and records the disk, the run and its output file.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve register ./lab/runs/42 --tag owner=dana
varve register ./lab/runs/42/out.dat
```

## 1. Measure the run again

This live disk read updates the run’s measurements and can change the
inventory others use. See
[Refresh](../concepts/refresh.md).

On your own Bucket, you pay for LIST requests on a live prefix refresh.
See [What a listing costs](../concepts/inventories.md#what-a-listing-costs).
Through a server, a Bucket read by the client is read on the client that
runs the command. To have the server read it instead, make the server its
reader: `varve storage edit SLUG --reader server`.

<!-- example: continue -->
```console
$ varve refresh ./lab/runs/42
Refreshed work:…/lab/runs/42 (1 file, … on disk)
…
Coverage:       full
Files:          1
…
```

For a long live read, add `--max-duration 60s` to set a deadline or `--max-entries 10000` to
limit how many entries Varve reads. Varve can replace a complete figure
with a lower bound when a cap stops it.

For the rules on capped reads, see [Refresh](../../api/v1/spec/api/refreshPath-limits.md#a-read-that-a-limit-stopped).

## 2. Measure after a file goes away

For the example, move the output to the empty run 43. Run this move only
if that destination is empty.

<!-- example: continue -->
```console
$ mv lab/runs/42/out.dat lab/runs/43/out.dat
```

Require a complete read before recording which paths have gone. With
`--require-full`, Varve leaves the previous figures in place if it cannot
finish the read.

Set a deadline on an unreliable mount. See
[A live read waits on a mount](known-limits.md#a-live-read-waits-on-a-mount).

<!-- example: continue -->
```console
$ varve refresh ./lab/runs/42 --max-duration 60s --require-full
Refreshed work:…/lab/runs/42 (0 files, … on disk)
…
Coverage:       full
Files:          0
…
```

## Check it worked

Find every path the refresh marked `absent`. The example shows the file
name and status of each match.

<!-- example: continue -->
```console
$ varve find ./lab/runs/42 --refresh-status absent --all -o json \
  | jq -r '.items[] | [(.path | split("/") | last), .observation.kind] | @tsv'
out.dat	absent
```

The old address of `out.dat` still has a row. The refresh found no file there. For the other filters, see the
[find reference](../reference/cli/find.md).

## Next

- [Update the record after a move](after-a-move.md)
- [Refresh on a schedule](refresh-on-a-schedule.md)
