# Change a storage's settings

Check a storage's saved settings and update them in place.

## Before you begin

Use a storage you already added. The example updates the Bucket
`archive`. To try it, add these two addresses to a fresh
[practice record](../concepts/record.md#example).

<!-- example: seed=empty -->
```sh
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive --no-live-listing
varve storage add s3://example-cold --s3-region eu-west-1 --slug cold
```

## 1. Find the entry to edit

List the Buckets in the record. Varve prints up to 100 rows by default.
Use `--all` if yours is missing.

<!-- example: continue -->
```console
$ varve storage list --kind bucket
ADDRESS   KIND    URI                   DESCRIPTION
archive:  bucket  s3://example-archive
cold:     bucket  s3://example-cold
```

Inspect the saved entry before changing it.

<!-- example: continue -->
```console
$ varve storage show archive
…
ID:                   bk_dc8qoe2ukvpo86sm3bq0
Kind:                 bucket
Protocol:             s3
URI:                  s3://example-archive
Live listing:         off
Inventory retention:  two
…
Region:               eu-west-1
…
```

Check the `URI` against the bucket you mean to change. `Protocol`
identifies the provider settings that apply. For the remaining fields,
read [Storage show output](../reference/cli/storage-show.md#output).

## 2. Rename the storage

The edit saves the new slug immediately. Anyone who uses the old slug
in a command or script needs to use the new one.

<!-- example: continue -->
```console
$ varve storage edit archive --slug atlas-archive
Updated atlas-archive
```

Use `atlas-archive` in the remaining commands.

## 3. Allow live listing

The edit itself costs nothing. After this, each live listing sends LIST
requests that the Bucket owner pays for.

<!-- example: continue -->
```console
$ varve storage edit atlas-archive --live-listing
Updated atlas-archive
```

To turn off live listing, use `--no-live-listing` in the edit.

## 4. Correct the S3 region

Supply the actual region of your bucket. The edit replaces the
recorded region and later requests use it.

<!-- example: continue -->
```console
$ varve storage edit atlas-archive --s3-region us-east-1
Updated atlas-archive
```

## 5. Keep older inventories

Choosing `all` keeps the listings Varve makes from now on. Changing the
setting deletes nothing. See [Inventories](../concepts/inventories.md).

<!-- example: continue -->
```console
$ varve storage edit atlas-archive --inventory-retention all
Updated atlas-archive
```

[All storage settings you can edit](../reference/cli/storage-edit.md)

## Check it worked

Show the entry under its new slug. Varve reads only the record.

<!-- example: continue -->
```console
$ varve storage show atlas-archive
Address:              atlas-archive:
…
Live listing:         on
Inventory retention:  all
…
Region:               us-east-1
…
```

The new address, live listing, retention and region should match your edits.

## Next

[Switch the inventory in use](switch-inventories.md)
