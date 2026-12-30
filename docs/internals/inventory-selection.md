# Selecting and retaining inventory files

An inventory row identifies listing files. Selection identifies the listing a storage
uses to answer reads. Completion, selection and deletion have different commit points.

An accepted import can remain completed even if it cannot be selected. Start with the
[importer](../../internal/storage/inventory_import.go), the
[commit](../../internal/storage/inventory_commit.go),
[selection transaction](../../internal/sqlite/inventory_use.go) and
[retention tests](../../internal/service/inventory_retention_test.go).

## Import identifies one listing

An import of a folder is a copy, checked where the copy is. An import of an address reads
the manifest and parts in place, at the object versions it records. Check readability, the
expected digest when supplied, storage identity, scope and listing times before a repeat of an
address is accepted. A repeat of a drop-off's handle is answered before anything is read.
[Listings a client commits](inventories.md#listings-a-client-commits)

An S3 listing may establish its Bucket by name alone. Keep that qualification on the
row. [Import checks](../../api/v1/spec/api/commitInventory.md#check-the-listing) ·
[TestImportRecordsACopy](../../internal/service/backend_inventories_test.go) ·
[TestCommitOfALocationAgain](../../internal/service/inventory_commit_location_test.go) ·
[TestImportMatchesAnS3ListingByName](../../internal/service/inventory_import_absence_test.go)

A reader uses the recorded location and manifest SHA-256. Each client request checks each
version it reads before it first reads it, a page that continues another and one answered from
a listing or a level already open included. The row's `ownership` says what is checked:

| `ownership` | Can its files change? | Check of a listing already open |
|---|---|---|
| `managed`, `received` | No. Varve writes them once, in a folder of the inventory's own, and a refresh adds a version beside the others under its digest. Only removing the inventory removes them. | The version's manifest is still in the folder. It is not read again. |
| `external` | Yes, by their owner. | The manifest is still the one recorded: by its pinned object version in an object store, by its bytes in a folder. |

Opening a listing reads the manifest and checks it against the recorded digest whoever owns it,
and is the request's check. The request's other reads of the version do not check again, so a
request begun before the listing was removed or replaced can finish on the version it started
with, and the next one is refused. A check that fails is not kept, and none is kept for another
request. A read-only server that answers from an answer it kept reads no inventory, and so
checks none.

Every part read from an object store is held to its pinned version, and one read from a folder
to the size its manifest records. An inventory the server may not read is refused before any
check. No check hashes every Parquet part on every read.

Reads that ask at once for a listing that is not open wait for one opening of it, and a request
that joined checks the version itself, since the opening can have read it earlier. The opening
ends when the last of them leaves, when the listings close, or after ten minutes.

Do not answer a failed inventory read from live storage.
[Cache lease](../../internal/listingread/inventory_browser.go) ·
[Check of a listing in place](../../internal/listingread/inventory_refresh.go) ·
[Look for a version of our own](../../internal/listingread/inventory_version.go) ·
[TestInventoryChildrenRefuseAChangedInventoryWithoutFallback](../../internal/service/inventory_listing_test.go)

## Selection rechecks the record

Prepare the read against the inventory's scope before opening the write transaction. In
the transaction, check the storage, inventory and manifest again.

A concurrent selection can change whether an imported prefix may displace the inventory
already in use. Keep that decision inside the transaction even when preflight already
checked it.
[Scoped import selection tests](../../internal/service/inventory_import_scope_test.go)

| Selection | Effect |
|---|---|
| Whole listing accepted for use | Publish its handle and observations together. Preserve independently newer observations. |
| Automatic use of an imported prefix | Keep a selected whole-storage listing. Otherwise the prefix can supply the selected handle. |
| Explicit use of an imported prefix | Settle registered paths within its scope. An ancestor query may have only partial evidence. |
| Automatic use refused | Record the use error. Keep the completed inventory and the prior selection. |

The [prefix read rules](../../api/v1/spec/api/commitInventory-prefix.md#what-is-read-while-it-is-in-use) specify what
each reader can answer above or outside the imported prefix. For the writes and late
registrations see [refresh publication](refresh-publication.md).
[TestImportPutsItInUse](../../internal/service/inventory_use_test.go)

## Retention follows commit

Apply retention only when a write successfully puts a new whole-storage listing of the
server's or a client's in use. After one of the server's, consider the ended whole-storage
listings of origin `server` and `client` for removal. After a client's, consider those of
origin `client` alone.

| Setting | Listings kept from that set |
|---|---|
| `latest` | The newly selected listing. |
| `two` (default) | That listing and the one it displaced, if any. |
| `all` | All of them. The cap below still applies to those of origin `client`. |

A manual selection and a retention-setting edit do not themselves discard inventories. An
import applies no retention, but
[the cap on unused copies](inventories.md#what-a-commit-keeps) can delete older ones.
Recovery during a read deletes nothing.
[Retention policy](../../internal/sqlite/inventory_retention.go) ·
[TestAReadThatSettlesAListingDropsNothing](../../internal/service/inventory_retention_test.go)
· [Settlement and retention contract](../../api/v1/spec/api/createInventory.md#one-transaction-settles-it)

Remove the older rows chosen by retention and applicable managed-folder registrations
in the settlement transaction. Only after commit may the worker remove their files. A
failed commit must leave the files usable.

Log a file-removal failure because the files can survive the rows that tracked them.
Observe newly registered folders after this cleanup so the live walk cannot count files
just dropped. [Post-commit work](../../internal/storage/inventory_list_settlement.go) ·
[TestASettledListingDropsTheOlderManagedListings and TestASettlementThatFailsToCommitDropsNothing](../../internal/service/inventory_retention_test.go)
