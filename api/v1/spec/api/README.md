# The HTTP API: rules

These pages are part of the HTTP contract in [`api/v1/openapi/`](../../openapi/).

## Rules that hold everywhere

- [Wire values, paths and measures](wire-rules.md)
- [Request checks and error precedence](request-checks.md)
- [Read an operation name](wire-rules.md#names-of-operations)

## Stability

The first release is 0.1. The `v1` of `/api/v1` and of this folder, and `info.version`, number the wire contract and not the release.
Every 0.x release serves these routes under `/api/v1`.
A *minor version* is 0.1 or 0.2. Its releases, for 0.1, are 0.1.0, 0.1.1 and every later 0.1.z.
All but the first are *patch releases*.

**Stable** is a promise that holds within a minor version. A request
that one release of it takes, every later release of it takes, and it
means the same there. A client written for one of them works with
every later one, as long as it keeps the rules for a client under
[*What may be added*](stability.md#what-may-be-added).

**From one minor version to the next** (0.1 to 0.2) a stable part may change only if the new minor version's release notes name the change.
The notes list every such change under a heading of their own.
A stable part they do not list stays as it was.
A stable part is meant to stay as it is and changes only for cause.
An experimental part is published to be tried and is expected to change.

See [what the stability promise covers](stability.md) and [which parts are experimental](stability.md#experimental).

## Rules of one operation

- [`refreshPath`](refreshPath.md)
- [`relinkPath`](relinkPath.md)
- [`registerPath`](registerPath.md)
- [`updatePath`](updatePath.md)
- [`applyPathBatch`](applyPathBatch.md)
- [`listTagValues`](listTagValues.md)
- [`listEntries`](listEntries.md)
- [`getUsage`](getUsage.md)
- [`getMachineUsage`](getMachineUsage.md)
- [`getFilePatterns`](getFilePatterns.md)
- [`addStorage`](addStorage.md)
- [`updateStorage`](updateStorage.md)
- [`removeStorage`](removeStorage.md)
- [`writeStorageMarker`](writeStorageMarker.md)
- [`getRecord`](getRecord.md)
- [`updateMachine`](updateMachine.md)
- [`checkMachineFilesystemMarkers`](checkMachineFilesystemMarkers.md)
- [`addCloudAccount`](addCloudAccount.md)
- [`updateCloudAccount`](updateCloudAccount.md)
- [`createInventory`](createInventory.md)
- [`importInventory`](importInventory.md)
- [`deleteInventory`](deleteInventory.md)
- [`resumeInventory`](resumeInventory.md)

## Rules of one schema

- [`AzureBlobSettings`](schemas/AzureBlobSettings.md)
- [`CloudAccount`](schemas/CloudAccount.md)
- [`CreateStorageRequest`](schemas/CreateStorageRequest.md)
- [`EntryKind`](schemas/EntryKind.md)
- [`EntrySort`](schemas/EntrySort.md)
- [`EntryWarning`](../../openapi/components/schemas/EntryWarning.yaml)
- [`EstimatedStorageCost`](schemas/EstimatedStorageCost.md)
- [`FilePatternSummary`](schemas/FilePatternSummary.md)
- [`FilesystemSettings`](schemas/FilesystemSettings.md)
- [`Inventory`](schemas/Inventory.md)
- [`InventoryResult`](schemas/InventoryResult.md)
- [`Measure`](schemas/Measure.md)
- [`NewS3Bucket`](schemas/NewS3Bucket.md)
- [`Observation`](schemas/Observation.md)
- [`PathFilter`](schemas/PathFilter.md)
- [`PathGroup`](schemas/PathGroup.md)
- [`PathGroupValue`](schemas/PathGroupValue.md)
- [`PathQuery`](schemas/PathQuery.md)
- [`PathSort`](schemas/PathSort.md)
- [`PathUsage`](schemas/PathUsage.md)
- [`RecordLocation`](schemas/RecordLocation.md)
- [`RecordStatus`](schemas/RecordStatus.md)
- [`RefreshRequest`](schemas/RefreshRequest.md)
- [`Server`](schemas/Server.md)
- [`Slug`](schemas/Slug.md)
- [`Storage`](schemas/Storage.md)
- [`StoragePatch`](schemas/StoragePatch.md)
- [`StoragePricing`](schemas/StoragePricing.md)
- [`UnreadEntriesOnly`](schemas/UnreadEntriesOnly.md)
- [`UsageAddress`](schemas/UsageAddress.md)
- [`UsageFigures`](schemas/UsageFigures.md)
- [`UsageParts`](schemas/UsageParts.md)

## Parameter rules

- [`UsageTagFilterParam`](schemas/UsageTagFilterParam.md)
