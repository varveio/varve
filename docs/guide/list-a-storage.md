# List a whole storage

Save a listing of a disk or Bucket and check which inventory Varve uses
for its sizes.

## Before you begin

Start at step 1 with the short name of your disk or Bucket in place of `work`.
For new storage, see [Add a bucket](add-a-bucket.md) or [Add a disk](add-a-disk.md).

For a one-off look at a local folder or Bucket prefix, `du` reads it live with live listing on and no inventory in use.
A live Bucket read sends LIST requests that the provider may charge to the owner.
Save a listing for fast repeat or offline reads. See [See sizes by folder](see-sizes.md).

To follow the example, start in an empty folder on a small disk you want
to list in full.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
```

## 1. Check what you will list

<!-- example: continue -->
```console
$ varve storage show work
…
URI:                  file://…
…
Path:                 …
…
```

For a disk, check the mount on the `Path` line. For a Bucket, check the
address on the `URI` line. To save just one folder, [import a listing](import-a-listing.md).

## 2. Start the listing and wait

- Varve reads every file name on the whole disk, including folders outside
  `lab`. This can take minutes. Run it only if you want those names and
  sizes saved in the record.
- On a Bucket, each run sends billable LIST requests. On your own bucket
  you pay for them. See [What a listing costs](../concepts/inventories.md#what-a-listing-costs).
- The new listing supplies the figures everyone sees in plain `du`. When it
  goes into use, Varve can delete older whole-storage listings it made.
  To keep them all, run `varve storage edit work --inventory-retention all` before starting.
- To keep an older listing, run `varve inventory show ID` first and copy
  the folder on its `Location` line.

<!-- example: continue -->
```console
$ varve inventory create work
inv_dc8q3fhr88g85r3s4feg completed (… files, … on disk), in use
stderr> note: work keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit work --inventory-retention all
```

To continue an interrupted listing, find its ID with `varve inventory list SLUG`
and run `varve inventory resume ID`. See [Troubleshooting an interrupted listing](troubleshooting.md#-cannot-be-resumed).

Through a server, the command itself lists a Bucket read by the client, or a
disk of the machine it runs on when that is not the server's. It lists into
a temporary folder (`TMPDIR`), sends the listing and waits. It refuses
`--no-wait`. If it is interrupted, run it again.
See [Listings sent to a server](../concepts/sent-listings.md).

## Check it worked

<!-- example: continue -->
```console
$ varve inventory list work
ID                        STORAGE  PREFIX  STATUS     ORIGIN  IN-USE  FILES  ON DISK  ENDED
inv_dc8q3fhr88g85r3s4feg  work             completed  server  yes         …        …  0s ago
```

The row for the ID printed by `create` should have `completed` under
`STATUS` and `yes` under `IN-USE`. `ORIGIN` says
[who made the listing](../concepts/inventories.md#who-made-the-listing). If the completion line did not end
in `in use`, see [Troubleshooting](troubleshooting.md#not-in-use-because).

## Next

[See sizes by folder](see-sizes.md)

To list a storage again you can also refresh its root with
`varve refresh SLUG:`. To list every disk you have added on this
machine, use `varve machine refresh`.
