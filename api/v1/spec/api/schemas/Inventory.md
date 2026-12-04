# Inventory: rules

`ownership` says whose the files are:

| `ownership` | How it came | Its files |
|---|---|---|
| `managed` | Varve listed the storage itself (`createInventory`, a refresh of the root, `refreshMachine`) | In Varve's record, at `location`. Varve wrote them and deletes them with the inventory or with its storage |
| `external` | A listing made elsewhere was attached (`importInventory`) | Where they were, at `location`. Varve reads them and never writes or deletes them |

`status` says where a listing is. Three statuses are active
(the storage is being listed) and four have ended:

| `status` | Meaning | Becomes |
|---|---|---|
| `pending` | Accepted; the attempt has not begun, and the lister has read nothing of the storage | `running`, `cancelling`, `interrupted`, `failed` |
| `running` | Being listed; `progress` moves | `cancelling`, `completed`, `interrupted`, `failed` |
| `cancelling` | Asked to stop, and not stopped yet | `cancelled`, `completed` |
| `completed` | Ended with a whole result, in `result` | nothing |
| `failed` | Ended without one; `error` says why | nothing |
| `cancelled` | Stopped because it was asked to | nothing |
| `interrupted` | Stopped without a result, in a way another attempt can carry on from; `interruption_reason` says why | `pending`, by `resumeInventory` |

`createInventory` says which of the four a listing ends in. An
external inventory is `completed` from the call that imports
it. Only a `completed` inventory can be in use.

What is set follows the status. `result` is set for
`completed` and null otherwise; `error` is set for `failed` and
null otherwise; `finished_at` is set for the four that have
ended and null for the three that are active; `progress` is null
unless the inventory is `running` or `cancelling`. Why a listing
ended without a result is said in one place for each such
status: `error` for `failed`, `interruption_reason` for
`interrupted`, and for `cancelled` the status itself.

An inventory's sizes are the two of [the opening
description](../wire-rules.md#sizes),
and they are in `result`: those of the whole storage, or of
the folder at `scope_prefix`. What its own files take is not
one of the two but `stored_bytes`, and a managed inventory's
folder is also a registered path (`updateStorage`, [*Varve's
folders for inventories*](../updateStorage.md)), measured as any path is.

Only an imported listing of an S3 bucket that was matched to
its Bucket by name has `storage_match`.

## storage_match

`name_only`: the listing records no S3 partition or
endpoint, and was matched to the Bucket by name
(`importInventory`, *A listing of an S3 bucket* in
spec/api/importInventory-checks.md). It is
recorded when the listing is imported and never changes.
The member is left out of every other inventory, and is
never null. Those are a managed inventory, which Varve
listed from the storage itself; an external one of a
Filesystem, of a GCS bucket or of an Azure container,
whose listing settles the whole identity or is refused;
and an external one of an S3 Bucket whose listing records
a partition or an endpoint, which is then the Bucket's.

## stage

The steps of an attempt come in one order and
never one after a later one: the attempt is `starting`,
then its lister runs and publishes its listing, and then
the published listing is read into the record as the
attempt is settled. `starting` is a value of this member,
and so is `requested`, which comes before it: a `pending`
inventory is `requested`, accepted, and then `starting`,
its lister being started. `publishing` is no value of this
member: it is the value `progress.phase` has while the
lister publishes its listing, which comes after `starting`
and before the listing is read into the record.
`importing` is a value of this member too, and of a
`running` or `cancelling` inventory alone, while the
listing its lister published is being read into the
record: a `pending` inventory is never `importing`. A
listing made elsewhere (`importInventory`) is recorded
`completed` at once and has no stage. The member is left
out of an inventory that has no step to tell, a `running`
or `cancelling` one that is not `importing` and one of
every other status: the server never sends it null.
Experimental.

## Related rules

- [A listing of an S3 bucket](../importInventory-checks.md#a-listing-of-an-s3-bucket)
