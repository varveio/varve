# The HTTP API: rules

These pages are part of the HTTP contract in [`api/v1/openapi/`](../../openapi/).

## Rules that hold everywhere

- [Wire values, paths and measures](wire-rules.md)
- [Request checks and error precedence](request-checks.md)
- [Descriptions and tags](tags-and-descriptions.md)
- [Read an operation name](wire-rules.md#names-of-operations)

## Stability

Varve is at 0.x. We try not to break existing commands, flags, fields and output, but anything may change in a minor release, and the release notes name what changed. A patch release fixes bugs and keeps them as they are.

The `v1` of `/api/v1` and of this folder, and `info.version`, number the wire contract and not the release.
The first number of `info.version` rises with a minor version that breaks a client: 2.0.0 is the first since 1.0.0.
Every 0.x release serves these routes under `/api/v1`.
A *minor version* is 0.1 or 0.2. Its releases, for 0.1, are 0.1.0, 0.1.1 and every later 0.1.z.
All but the first are *patch releases*.

See [what the rule covers and what a client tolerates](stability.md).

## Rules of one operation

- [`refreshPath`](refreshPath.md)
- [`beginPathRefresh`](beginPathRefresh.md)
- [`completePathRefresh`](completePathRefresh.md) ([refresh patches](completePathRefresh-patch.md))
- [`relinkPath`](relinkPath.md)
- [`registerPath`](registerPath.md)
- [`updatePath`](updatePath.md)
- [`applyPathBatch`](applyPathBatch.md)
- [`listTagValues`](listTagValues.md)
- [`listEntries`](listEntries.md)
- [`getUsage`](getUsage.md)
- [`getMachineUsage`](getMachineUsage.md)
- [`getPathPatterns`](getPathPatterns.md)
- [`addStorage`](addStorage.md)
- [`checkNewStorage`](checkNewStorage.md)
- [`checkStorage`](checkStorage.md)
- [`updateStorage`](updateStorage.md)
- [`removeStorage`](removeStorage.md)
- [`writeStorageMarker`](writeStorageMarker.md)
- [`getRecord`](getRecord.md)
- [`addMachine`](addMachine.md)
- [`updateMachine`](updateMachine.md)
- [`checkMachineFilesystemMarkers`](checkMachineFilesystemMarkers.md)
- [`addCloudAccount`](addCloudAccount.md)
- [`updateCloudAccount`](updateCloudAccount.md)
- [`createInventory`](createInventory.md)
- [`reserveDropOff`](reserveDropOff.md)
- [`uploadDropOffFile`](uploadDropOffFile.md)
- [`commitInventory`](commitInventory.md)
- [`deleteInventory`](deleteInventory.md)
- [`resumeInventory`](resumeInventory.md)
- [`analyzeInventory`](analyzeInventory.md)

## Rules of one schema

- [`BucketOptions`](schemas/BucketOptions.md)
- [`CloudAccount`](schemas/CloudAccount.md)
- [`CreateStorageRequest`](schemas/CreateStorageRequest.md)
- [`EntryKind`](schemas/EntryKind.md)
- [`EntrySort`](schemas/EntrySort.md)
- [`EntryWarning`](../../openapi/components/schemas/EntryWarning.yaml)
- [`EstimatedStorageCost`](schemas/EstimatedStorageCost.md)
- [`PathPatterns`](schemas/PathPatterns.md)
- [`FilesystemSettings`](schemas/FilesystemSettings.md)
- [`Inventory`](schemas/Inventory.md)
- [`InventoryResult`](schemas/InventoryResult.md)
- [`Measure`](schemas/Measure.md)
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

- [`UsageQueryParam`](schemas/UsageQueryParam.md)
