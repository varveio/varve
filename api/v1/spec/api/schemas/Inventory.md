# Inventory: rules

Three members say three separate things.

| Member | The question it answers |
|---|---|
| [`origin`](#origin) | Who made the listing, and was it made for this inventory? |
| [`files_kept`](#files_kept) | Where are its files, and whose are they? |
| [`refreshable`](#refreshable) | May a live refresh change it? |

## origin

| `origin` | Where the listing came from | What it covers |
|---|---|---|
| `server` | The server listed the storage itself (`createInventory`, `refreshMachine`). | The whole storage |
| `client` | A client that reads the storage listed it to make this inventory, and committed the listing (`commitInventory`). The storage is a Filesystem of another machine than the server's, or a Bucket whose `reader` is `client`. | The whole storage |
| `imported` | The listing existed already, whoever made it and whenever. A client committed it (`commitInventory`). | The whole storage, or one folder or key prefix |

These pages call an inventory *managed* when its `origin` is `server`, and *imported* when it is `imported`.
`origin` never changes. For an imported inventory, `imported_from` can say where the listing was before Varve had it.
[`Storage.inventory_retention`](Storage.md#inventory_retention) never deletes an imported inventory. Unless the setting is `all`, a [cap on copies](../commitInventory.md#what-is-kept) can.

## files_kept

| `files_kept` | Where the files are | Who deletes them |
|---|---|---|
| `in_record` | In Varve's record, at `location`, or, from a server with no home, under a folder `location` only names (`Inventory.location`). Varve wrote them. | Varve, with the inventory or with its storage. |
| `in_place` | At `location`, which Varve does not own: the URI of a key prefix in an object store. Varve only reads them. | Whoever keeps them. Varve never writes or deletes them. |

It never changes. A managed inventory is always `in_record`.
A record can hold inventories kept in place in a folder of the server's machine, whose `location` is an absolute path. They stay readable, their figures are summed like a copy's, and no operation records another.
[`commitInventory`](../commitInventory.md#copied-or-kept-in-place) says which a committed listing is.
Each operation that reads an inventory opens its files at `location`, whichever it is.
`removeStorage` lists the locations it leaves behind.

## refreshable

`refreshable` is true when a live refresh of a folder or prefix may write what it read into this inventory, as a new version ([`refreshPath`](../refreshPath-publication.md#update-the-inventory-in-use)).

| Inventory | `refreshable` |
|---|---|
| `completed`, of the whole storage, with `files_kept` `in_record`, whatever its `origin`, except a report | true |
| `completed`, converted from [a store's own report](InventoryResult.md#report) | false |
| `completed`, with `files_kept` `in_place` | false |
| `completed`, of one folder or key prefix | false |
| Any other `status` | false |

A client reads this member. It never works it out from `origin`.
A refresh writes only into the inventory in use. Where that inventory is not `refreshable`, a refresh of a registered path records its measurement alone.
One read can still be impossible to write into an inventory that is `refreshable`; it then records its measurement alone too.

## status

`status` says where a listing is. Three statuses are active
(the storage is being listed, or a committed listing is being read) and four have ended:

| `status` | Meaning | Becomes |
|---|---|---|
| `pending` | Accepted; the attempt has not begun, and the lister has read nothing of the storage | `running`, `canceling`, `interrupted`, `failed` |
| `running` | Being listed, or a committed listing being read; `progress` moves | `canceling`, `completed`, `interrupted`, `failed` |
| `canceling` | Asked to stop, and not stopped yet | `canceled`, `completed` |
| `completed` | Ended with a whole result, in `result` | nothing |
| `failed` | Ended without one; `error` says why | nothing |
| `canceled` | Stopped because it was asked to | nothing |
| `interrupted` | Stopped without a result, in a way another attempt can carry on from; `interruption_reason` says why | `pending`, by `resumeInventory` (except managed report conversions and committed listings, which are not resumable: `resumable: false`; a conversion has `resume_reason: null`) |

`createInventory` says which of the four a listing ends in, and
`commitInventory` ([*How it ends*](../commitInventory.md#how-it-ends)) which
of them the inventory of a committed listing does. That one is `running` from
the call that records it, and never `pending`. Only a `completed` inventory can
be in use.

What is set follows the status. `result` is set for
`completed` and null otherwise; `error` is set for `failed` and
null otherwise; `finished_at` is set for the four that have
ended and null for the three that are active; `progress` is null
unless the inventory is `running` or `canceling`. Why a listing
ended without a result is said in one place for each such
status: `error` for `failed`, `interruption_reason` for
`interrupted`, and for `canceled` the status itself.

An inventory's sizes are the two of [the opening
description](../wire-rules.md#sizes),
and they are in `result`: those of the whole storage, or of
the folder at `scope_prefix`. What its own files take is not
one of the two but `stored_bytes`, and a managed inventory's
folder is also a registered path (`updateStorage`, [*Varve's
folders for inventories*](../updateStorage.md)), measured as any path is.

Only a listing of an S3 bucket that a client committed, or a managed
report conversion of an S3 bucket, that was matched to its Bucket by
name has `storage_match`.

## storage_match

`name_only`: the listing or converted report records no S3 partition or
endpoint, and was matched to the Bucket by name
(`commitInventory`, *A listing of an S3 bucket* in
spec/api/commitInventory.md). It is
recorded when the listing is committed or settled and never changes.
The member is left out of every other inventory, and is
never null. Those are a direct managed listing, which Varve
listed from the storage itself; one a client committed,
of a Filesystem, of a GCS bucket or of an Azure
container, whose listing settles the whole identity or is
refused; and one of an S3 Bucket
whose listing or report records a partition or an endpoint, which is
then the Bucket's.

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
`running` or `canceling` inventory alone, while the
listing its lister published is being read into the
record: a `pending` inventory is never `importing`. A
listing a client commits (`commitInventory`) was made
elsewhere and has no stage. The member is left
out of an inventory that has no step to tell, a `running`
or `canceling` one that is not `importing` and one of
every other status: the server never sends it null.

## Related rules

- [A listing of an S3 bucket](../commitInventory.md#a-listing-of-an-s3-bucket)
