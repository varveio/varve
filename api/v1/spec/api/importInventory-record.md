# Which listing it is

An external inventory identifies one listing by its recorded `location` and the manifest digest in `result.manifest_digest`.
It is never the place alone, whatever is put there later.

## Store the location

Two locations are the same when their stored forms are equal. Store `location` as follows.

For a path, store an absolute path. Remove `.`, `..`, empty components and a final `/` as text. Follow no symbolic link.
For a URI, keep its scheme and bucket as given. For `az://`, keep the storage account and container as given.
Keep the key prefix character for character, adding one `/` at its end when it is not empty and does not end in one.
Nothing else of a key prefix is changed: no `/` is removed and none is merged with the one beside it.
For a URI, read the object whose key is the stored prefix followed by `manifest.json`. For a path, read the file of that name in the folder.

| URI example | Manifest key |
|---|---|
| `s3://example-inventories/archive/2026-11-20` with or without one final `/` | Both spellings give `archive/2026-11-20/manifest.json`. |
| `s3://example-inventories/archive//` | This is another location. Its manifest is `archive//manifest.json`. |

## A repeat is safe

For this storage, the same `location` and manifest digest identify the same inventory. Return it with status 200 and `created: false`. Leave the recorded listing unchanged.
A listing at the same location with another manifest digest gets a new inventory ID. The earlier inventory stays in the record. No read uses it while another listing occupies its place.

## Reading it afterwards

Every read of an inventory, managed or external, opens the listing where it is and first checks that the manifest there has the digest recorded.
Two kinds of answer read no listing and make no such check.
One is an answer from the totals and patterns `analyzeInventory` stored for the inventory in use at its recorded manifest: a usage report or patterns they answer (*Stored totals* in [`getUsage`](getUsage.md), *What is read* in [`getPathPatterns`](getPathPatterns.md)) and the grouped figures of `queryPaths`.
The other is a read-only server answering a read it has answered before from the answer it kept ([`Server`](schemas/Server.md#a-read-only-server), *What it keeps*).
If the listing is gone, unreadable or has another manifest digest, the reader does not read it. [`Storage.inventory_id`](schemas/Storage.md#inventory_id) gives the single outcome. It lasts while the check fails and no longer.
Two inventories never read the same bytes under two IDs. After replacement, only the inventory imported from the new listing reads it.

## What is recorded

The server assigns a new inventory its own ID, whatever the listing calls itself.
It sets `ownership` to `external` and `status` to `completed`. The `result` reports the manifest's listing times, counts and sizes.
Its `coverage` is `full` only when the manifest shows the listing reached the end of the tree or whole storage it lists, read every entry and filtered nothing.

The server sums the figures from the listing's rows, with one exception.
For a listing of a whole Bucket in an object store that no refresh has written into, it reads only the rows its checks read ([*What the server reads*](importInventory-checks.md#what-the-server-reads)).
`file_count` is the number of rows the manifest's parts hold, one for each object, which the end of each file confirms.
`size_bytes` is null, or 0 when the listing holds no object, and `unsized_files` equals `file_count`, until an inventory analysis of it sums them ([`analyzeInventory`](analyzeInventory.md)). A read of the inventory, such as putting it in use, sums the sizes the rows record for the paths it reads.

`scope_prefix` is null for a whole-storage listing. For a listing of one prefix, it holds the folder or key prefix.
The figures for one prefix cover the entries at and under it. An entry outside the stated prefix fails the lister's own checks (`not_a_listing`).
The server neither creates nor registers a folder in Varve's record for the inventory.

## Its use

A listing of one prefix can be the inventory in use. [`updateStorage`](../../openapi/paths/storage-by-storage.yaml) puts it in use with the checks it makes of any inventory ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id)).
A storage has one inventory in use. Selecting the prefix listing replaces the whole-storage listing in use. Select the whole listing the same way to switch back.
The server never reads the two listings together. It adds no figure of one to the other.

Unless `use` is false, the import tries to put the inventory in use, subject to the prefix exception below.
It applies the checks of `StoragePatch.inventory_id` ([*Putting an inventory in use*](schemas/StoragePatch.md#inventory_id)) on a repeat as on a first import.
If those checks refuse the switch, the import stands. The answer carries the inventory, not in use, with `use_error`.
With `use: false` the import records the inventory and the storage keeps the inventory it had.

Unless `use` is false, the import tries to put a listing of one prefix in use only when the storage has no whole-storage listing in use.
When a whole-storage listing is in use, the import records the prefix listing and leaves the whole listing in use.
In that case, even though `use` is not false, the call makes no attempt to switch and sets no `use_error`, just as with `use: false`.
The answer for that prefix inventory carries `in_use` false and the recorded `use_error`. A call that tries nothing neither sets nor clears it.
On a first such import the error is null. On a repeat it is what an earlier call that tried and was refused left there.

As for every import, return 201 when this call recorded the prefix listing. On a repeat, return 200 with `created: false` and the same ID.
While a Filesystem folder listing is not in use, [`refreshPath`](refreshPath-named-listing.md#a-listing-named) reads it when a request names it by `inventory_id`, as for a listing made here.
While a Bucket prefix listing is not in use, no operation reads the listing. `listInventories` and `getInventory` return the inventory with its figures.
