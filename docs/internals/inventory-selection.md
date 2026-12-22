# Selecting and retaining inventory files

An inventory row identifies listing files. Selection identifies the listing a storage
uses to answer reads. Completion, selection and deletion have different commit points.

An accepted import can remain completed even if it cannot be selected. Start with the
[importer](../../internal/storage/inventory_import.go),
[selection transaction](../../internal/sqlite/inventory_use.go) and
[retention tests](../../internal/service/inventory_retention_test.go).

## Import identifies one listing

Import reads the manifest and parts in place. Refuse the managed inventory store as an
external location because Varve controls the lifetime of those files. Check
readability, expected digest when supplied, storage identity, scope and listing times
before accepting a repeat.

An S3 listing may establish its Bucket by name alone. Keep that qualification on the
row. [Import checks](../../api/v1/spec/api/importInventory-checks.md) ·
[TestImportLeavesListingsInTheManagedStoreAlone](../../internal/service/inventory_import_test.go)
·
[TestImportMatchesAnS3ListingByName](../../internal/service/inventory_import_absence_test.go)

A reader uses the recorded location and manifest SHA-256. Even a cached open listing
rechecks the manifest for the version it is about to serve.

Changing one byte can invalidate that handle while leaving every object row unchanged.
This check covers the manifest bytes. It does not require hashing every Parquet part on
every read.

Do not answer a failed inventory read from live storage.
[Cache lease](../../internal/listingread/inventory_browser.go) ·
[Manifest check](../../internal/listingread/inventory_refresh.go) ·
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

The [prefix read rules](../../api/v1/spec/api/importInventory-reads.md) specify what
each reader can answer above or outside the imported prefix. For the writes and late
registrations see [refresh publication](refresh-publication.md).
[TestImportInventoryPutsItInUse](../../internal/service/inventory_use_test.go)

## Retention follows commit

Apply retention only when a write settles and successfully puts a new managed
whole-storage listing in use. Consider only ended managed whole-storage listings for
removal.

| Setting | Listings kept from that set |
|---|---|
| `latest` | The newly selected listing. |
| `two` (default) | That listing and the managed listing it displaced, if any. |
| `all` | Every listing. |

A manual selection, a retention-setting edit and an external import do not themselves
discard inventories. Recovery during a read deletes nothing.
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
