# Managed inventory attempts

An inventory ID can outlive the process listing its files. Before changing cancellation
or recovery, distinguish the identity of the inventory, the numbered attempt and the
process holding its workspace. Read the
[admission code](../../internal/storage/inventory_list_create.go),
[settlement code](../../internal/storage/inventory_list_settlement.go) and
[lister tests](../../internal/service/inventory_lister_test.go) together.

## Admission

Resolve the listing target once. A concurrent edit to the record must not redirect the
new attempt to a different path.
[TestCreateInventoryListsThePlaceItChecked](../../internal/service/inventory_create_place_test.go)

Reject an inapplicable anonymous setting, another machine's Filesystem or unsupported
Bucket settings before joining an attempt. Joining active work starts no new worker.
Bucket admission performs no provider probe.
[Create checks](../../api/v1/spec/api/createInventory.md) ·
[TestCreateInventoryRefusesWhatItDoesNotList](../../internal/service/inventory_lister_test.go)

A new Filesystem attempt checks reachability, the expected marker and the source path,
including symlink and name checks. The managed child opens that path again.

A volume change between these opens can leave it listing a different folder. The
preflight test documents this gap with an explicit skip.
[TestCreateInventoryListsTheMarkedVolumeItChecked](../../internal/service/inventory_create_preflight_test.go)

Take ownership **before inserting the pending row**. Otherwise a concurrent reader
could settle a listing that is still starting.

The partial unique index in the [record](record.md) arbitrates concurrent inserts. The
loser checks the winning inventory before joining it.
[TestCreateInventoryJoinsTheListingOnItsWayAndCloseInterruptsIt](../../internal/service/inventory_lister_test.go)

## Workspace and shutdown

The managed workspace is `inventories/STORAGE-ID/INVENTORY-ID/` under the home the
[runner](../../internal/listingrun/runner.go) is given (`listingrun.Options.Home`; for
`varve`, the record's home). The manifest and parts live inside. The lock files and attempt-specific reports
and logs are siblings of the run directory.

Inspect the directory that was held, even if its old name now points elsewhere.
[Workspace layout](../../internal/swathlist/inventory.go) ·
[TestTheListingStaysInTheFolderItsInventoryWasHeldIn](../../internal/service/inventory_lister_test.go)

The child running Swath inherits the owner lock.

The parent alone holds the supervisor lock. Closing the lister asks its children to
stop. Explicit cancellation also records the request so that another process can
initiate shutdown.

The owner watches that row. After the ten-second stop allowance the runner kills a
child that still has not exited. A repeated cancel of an ended inventory returns its
settled state. [Attempt control](../../internal/storage/inventory_attempt.go) ·
[Bounded stop](../../internal/listingrun/attempt.go)

Two failure modes need distinct tests. One kills the carrier. The others send
cancellation through another record handle or make the lister ignore it.
[TestAListerWhoseCarrierWasKilledExitsWithinTheAllowance](../../internal/service/inventory_attempt_linux_test.go)
·
[TestACancelThroughAnotherRecordStopsTheListing and TestACancelIsBoundedWhenTheListerIgnoresIt](../../internal/service/inventory_attempt_test.go)

## Evidence at settlement

The worker tries to settle before releasing ownership. Read the cancel state again
before writing so a concurrent cancel cannot be lost.

A reader finding an active row with no carrier inspects the files, settles and rereads
the row.

Use evidence from that attempt. These cases distinguish a completed listing from an
attempt that merely stopped. See
[listingEnd](../../internal/storage/inventory_list_settlement.go), the
[inventory status contract](../../api/v1/spec/api/schemas/Inventory.md) and
[how a listing ends](../../api/v1/spec/api/createInventory.md#how-it-ends).

| Evidence | Result |
|---|---|
| Readable result for this storage reached the end of its scope | Completion wins over a concurrent cancel. Unreadable entries can still make coverage truncated. |
| No whole result and cancellation requested | Canceled, including when the workspace is unreadable. |
| Failed to start, definitive failure report, short finished listing or unreadable workspace | Failed. |
| Stopped or lost worker with no decisive result | Interrupted. Preserve the reason when evidence supplies one. |

[TestReadsSettleAListingNoProcessCarries and TestCreateInventoryOfAListingShortOfItsEndFails](../../internal/service/inventory_lister_test.go)
· [TestCompletionWinsOverACancel](../../internal/service/inventory_attempt_test.go)

A resume reacquires the interrupted managed inventory's folder and rechecks competing
work and storage. Keep the same inventory ID and original credential mode. Increment
the attempt only on admission.

Resume from a checkpoint if present. An unusable journal can fail the attempt. Without
one, clear only recognized unfinished output before restarting.

A missing workspace cannot be resumed.
[Resume contract](../../api/v1/spec/api/resumeInventory.md) ·
[TestABucketListingResumesUnderItsIDFromItsCheckpoint](../../internal/service/inventory_attempt_test.go)
·
[TestAResumeAfterTheBucketIsMadeAnonymousListsWithCredentials](../../internal/service/inventory_resume_mode_test.go)
· [Workspace recovery tests](../../internal/service/inventory_attempt_files_test.go)

Settlement records the result and applicable managed-folder registrations together.
Selection determines which figures readers see and whether older files may be removed.
[Inventory selection and retention](inventory-selection.md)
