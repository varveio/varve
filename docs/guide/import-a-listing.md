# Import a listing

Use a Swath listing to browse a whole disk or Bucket, or a single folder or key prefix.

## Before you begin

Find your storage's slug and the listing's location. That is a folder on the
machine where you run the command, or an address in S3, Google Cloud Storage
or Azure. Keep `manifest.json` and all its parts together there.
[Listing location rules](../../api/v1/spec/cli/commands/inventory-import.md).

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
The listing's location decides what Varve keeps.

| Location | What Varve does | Afterwards |
| --- | --- | --- |
| A folder | Copies the listing into the record | You can delete the folder |
| A cloud address, such as `s3://example-inventories/archive` | Leaves the listing there and reads it there each time | Leave the listing there unchanged. The account that hosts it can be charged for each read |

- Importing the same folder twice makes two inventories.
- `varve serve` accepts imports by address only under the prefix its operator
  allows with `varve serve --allow-import-from s3://example-inventories`.
  Without a server, any address that your credentials can read works.
- For a whole Bucket listing at a cloud address, Varve counts the objects and
  shows their size as unknown. To sum the sizes, run `varve inventory analyze`.
  Putting the listing in use reads the sizes of the registered paths, unless it
  holds more than 1,000,000 objects.

<!-- example: continue -->
```console
$ receipt=$(varve inventory import work ./listing --no-use -o json)
$ id=$(printf '%s\n' "$receipt" | jq -er '.inventory.id')
$ printf '%s\n' "$receipt" | jq -c '.inventory | {scope_prefix, origin, files_kept, in_use}'
{"scope_prefix":"…/lab/runs/42","origin":"imported","files_kept":"in_record","in_use":false}
```

Without `--no-use`, a usable import goes into use, unless a whole-storage
listing is in use already and the import covers one folder or is older.
For what `origin` and `files_kept` mean, see [Inventories](../concepts/inventories.md#who-made-the-listing).

### A report the store made

S3 Inventory and similar services write a report of a Bucket on a schedule. Convert and import
one in a single step by naming its format: give LOCATION as the report's address, such as
`s3://example-reports/archive/2026-11-24T01-00Z/manifest.json`, with `--format s3-inventory`.
`varve inventory import --help` lists the formats, what each reads, and its options.

A report can lack changes made shortly before its time. Varve takes it to be current through 48
hours earlier, so it does not replace a newer measurement, and it does not call a path you
registered since then missing. A live refresh does not write into it.
[The rule](../../api/v1/spec/api/schemas/InventoryResult.md#current_through).

## 3. Put the imported listing in use

This replaces the listing other readers see and updates measurements for
registered paths it covers. When reading a one-folder inventory, browsing a sibling
fails and totals above the folder can be incomplete.

<!-- example: continue -->
```console
$ varve inventory use "$id"
Using inv_dc8rijcrqvjisid5h7h0 for work
…
```

## Check it worked

Check the selected ID before browsing a folder in the listing. The example
matches the ID from the import. It then deletes the imported folder and reads
run 42 from Varve's copy.

<!-- example: continue -->
```console
$ varve storage show work -o json | jq --arg id "$id" '.inventory_id == $id'
true
$ rm -r listing
$ varve ls ./lab/runs/42 --fields display_name,kind
Inventory as of 2026-12-03 18:47 UTC · 0s ago
NAME     KIND
out.dat  file
```

## Next

- [Listings sent to a server](../concepts/sent-listings.md)
- [Switch the inventory in use](switch-inventories.md)
- [Troubleshoot an unusable import](troubleshooting.md#not-in-use-because)
