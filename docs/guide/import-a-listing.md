# Import a listing

Use a Swath listing to browse a whole disk or Bucket, or a single folder or key prefix.

## Before you begin

Find your storage's slug and the listing's location. Keep `manifest.json` and
all its parts together where the server can read them. A remote listing
can stay at its cloud address. [Listing location rules](../../api/v1/spec/cli/commands/inventory-import.md).

How you list one folder of a local disk depends on your system:

- On Windows, list with `--metadata links`. A `--metadata stat` listing
  imports with no files counted and its coverage truncated.
- On macOS, Varve refuses a one-folder Swath listing on the Data volume,
  such as a folder under `/Users`, because of path aliasing. Listings
  that Varve makes are not affected.

For the example, have `jq` on your path and use a fresh [practice record](../concepts/record.md#example).

Varve includes the Swath lister. For the standalone command, follow the
[Swath installation guide](https://varve.io/swath/docs/install/).

The example writes one file and saves the names and sizes under run 42
in a new `listing` folder. It reads only that run.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve swath list lab/runs/42 --one-file-system --metadata stat -o listing
```

## 1. Check which storage the listing covers

<!-- example: continue -->
```console
$ jq -c '.extensions.swath.source' listing/manifest.json
{"kind":"local","uri":"…/lab/runs/42"}
$ varve storage show work
…
Path:                 …
…
```

Check that the source folder belongs to the mount on the `Path` line.
For a Bucket, match the bucket name and provider to the address on the
`URI` line. [Two services have the same S3 bucket name](known-limits.md#two-services-have-the-same-s3-bucket-name).

## 2. Record the listing

Import with `--no-use` to inspect the new inventory before changing reports.
Varve reads the listing where it lives. For a remote listing, those
reads can incur charges for the account that hosts it. For a whole
Bucket listing at a cloud address, Varve checks each file but does not
read every object: the inventory counts the objects and shows their
size as unknown until `varve inventory analyze` sums them. Putting it in
use reads the sizes of the registered paths, and of none when the
listing holds more than 1,000,000 objects: the analysis reads those.

<!-- example: continue -->
```console
$ receipt=$(varve inventory import work ./listing --no-use -o json)
$ id=$(printf '%s\n' "$receipt" | jq -er '.inventory.id')
$ printf '%s\n' "$receipt" | jq -c '.inventory | {scope_prefix, ownership, in_use}'
{"scope_prefix":"…/lab/runs/42","ownership":"external","in_use":false}
```

Without `--no-use`, a usable whole-storage import goes into use. A
one-folder import leaves an existing whole-storage selection in place.

## 3. Put the imported listing in use

This replaces the listing other readers see and updates measurements for
registered paths it covers. When reading a one-folder inventory, browsing a sibling
fails and totals above the folder can be incomplete. Reads of a remote
listing can incur charges.

<!-- example: continue -->
```console
$ varve inventory use "$id"
Using inv_dc8rijcrqvjisid5h7h0 for work
…
```

## Check it worked

Check the selected ID before browsing a folder in the listing. The example
matches the ID from the import, then reads run 42.

<!-- example: continue -->
```console
$ varve storage show work -o json | jq --arg id "$id" '.inventory_id == $id'
true
$ varve ls ./lab/runs/42 --fields display_name,kind
Inventory as of 2026-12-03 18:47 UTC · 0s ago
NAME     KIND
out.dat  file
```

## Next

- [Switch the inventory in use](switch-inventories.md)
- [Troubleshoot an unusable import](troubleshooting.md#not-in-use-because)
