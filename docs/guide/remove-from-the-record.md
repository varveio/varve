# Remove something from the record

Remove a registration, inventory, storage or cloud account while keeping the data in storage.

## Before you begin

Choose the step for the entry you want to remove. Varve has no undo.
To keep a way back, first [back up the record](backup.md).

For the example, use an empty folder and a [practice record](../concepts/record.md#example).

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42
touch lab/runs/42/out.dat
varve storage add lab --slug work
varve register ./lab/runs/42 --no-refresh --tag owner=dana
varve register ./lab/runs/42/out.dat --no-refresh
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
varve cloud-account add 'Lab AWS' --provider aws --slug lab-aws
varve storage edit archive --cloud-account lab-aws
```

## 1. Unregister a path

Varve refuses to unregister a path with a description, direct tags or
attributes unless you use `--force`, which permanently deletes them with
the registration. Children stay registered and lose the tags they
inherited from it. Here the file has no other owner, so it moves to the
`—` row in owner totals.

<!-- example: continue -->
```console
$ varve unregister ./lab/runs/42 --force
Unregistered work:…/lab/runs/42
  Tags: owner=dana
```

## 2. Remove an inventory

Find the finished listing's ID with `varve inventory list work`. If
`IN-USE` says `yes`, clearing the selection takes its figures out of use
for everyone. To clear it, run `varve storage edit work --no-inventory`.

Removing the inventory deletes its entry and any listing files kept in the
record. The folder or address you imported from stays as it is. Run
`varve inventory remove ID` with the ID you chose.

## 3. Remove a storage

Varve refuses removal if the storage has registered paths or inventories.

- `--force` deletes the storage and all its registered paths, including their descriptions, tags and attributes.
- Varve also deletes its inventories and the listing files kept in the record. Listings kept in place and disk markers stay.
- Re-adding the storage restores none of the deleted entries.

<!-- example: continue -->
```console
$ varve storage remove work --force
Removed Filesystem work
  2 registered paths
```

## 4. Remove a cloud account

Get the ID from `varve cloud-account show lab-aws` and find it in the
Bucket list. For one Bucket, `varve storage show BUCKET` gives the
account slug on its `Cloud account` line.

<!-- example: continue -->
```console
$ varve storage list --kind bucket --all --fields slug,cloud_account_id
ADDRESS   CLOUD-ACCOUNT
archive:  ca_dc8rj5b9u9h907m5eqe0
```

Unlink each Bucket first. A Bucket that used the account's AWS profile
loses that source of credentials.

<!-- example: continue -->
```console
$ varve storage edit archive --remove-cloud-account
Updated archive
```

Removal deletes the account entry from this record. The provider account stays open.

<!-- example: continue -->
```console
$ varve cloud-account remove lab-aws
Removed cloud account lab-aws
…
```

## Check it worked

Only the Bucket remains in the storage list. The file still exists on disk.

<!-- example: continue -->
```console
$ varve storage list --all
ADDRESS   KIND    URI                   DESCRIPTION
archive:  bucket  s3://example-archive
$ ls lab/runs/42/out.dat
lab/runs/42/out.dat
```

## Next

[Switch the inventory in use](switch-inventories.md)
