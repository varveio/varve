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

## Listings a client commits

`commitInventory` records a listing the server did not make. The row's `ownership` says
whose the files are, and `origin` who made the listing.

| `ownership` | The files | `origin` |
|---|---|---|
| `managed` | Varve's, listed by the server | `server` |
| `received` | Varve's copy of a listing at a drop-off | `client` or `imported` |
| `external` | Kept in place, at an address in an object store. An older record can hold one in a folder. | `imported` |

Every check of `Managed` trusts what the lister vouched for, so a received listing is not
managed, although its files live and die as a managed listing's.
[Commit contract](../../api/v1/spec/api/commitInventory.md) ·
[Commit of a drop-off](../../internal/storage/inventory_commit.go) ·
[Commit of an address](../../internal/storage/inventory_commit_location.go) ·
[The command's half](../../internal/cli/send_listing.go)

### The drop-off folder

Drop-offs live in `drop-offs/` under the home, one folder each:
`drop-offs/STORAGE-ID/NAME/`. The folder is all the state there is: no table and no memory of
a process. So several processes on one home honor the same handles and count the same
limits, and a restart loses nothing.

`NAME` is the first half of the handle's SHA-256, so no path tells a handle.
[Package comment, with every file](../../internal/dropoff/dropoff.go)

| File of a drop-off | What it is |
|---|---|
| `state` | Its kind, origin, bound, expiry and commit key, written once and last. Without it there is no open drop-off. |
| `ended` | The same file, renamed once the drop-off is over. |
| `used` | How many files an `upload` has and their bytes. It is counted again when missing. |
| `lock` | Held shared by each upload, and alone by the commit. |
| `files/` | The listing's files. A `server_folder` client writes here itself. |

At the top of `drop-offs/`:

| File | What it is |
|---|---|
| `lock` | Held for each short decision about the folder, and never while a body arrives. |
| `receiving-1.lock`, `receiving-2.lock` | One turn each to receive a file. |
| `receiving-N.part`, `receiving-N.target` | The bytes arriving in that turn, and which file they are. |
| `committing-1.lock`, `committing-2.lock` | One turn each to commit. |
| `committing-N.bytes` | How many bytes that commit's copy takes, counted among those the server holds. |

The first cleanup makes the four turn-lock files, and they stay. The system frees a lock
when its process ends, and the next holder of a turn clears what the last one left.
[Turns](../../internal/dropoff/turn.go) ·
[TestAStoppedUploadLeavesItsTurn](../../internal/dropoff/race_test.go) ·
[TestOpenDropOffsAreCountedAcrossProcesses](../../internal/dropoff/dropoff_test.go)

An upload's body streams outside `requestBodies`. The server moves the read deadline ahead
(throttled to at most once per second), never past the 30-minute allowance, which also ends the
request's context. Either deadline is 408; a mid-stream disconnect is 499 `CANCELED`. The log has
one `Info` line for each file, with IDs, the bytes read and a refusal's code, and never a name or
a handle.
[drop_offs.go](../../internal/server/drop_offs.go) ·
[upload_body.go](../../internal/server/upload_body.go) ·
[TestAnUploadEndsAtItsAllowance and TestDropOffsAreLogged](../../internal/server/drop_offs_test.go)

### Local server tuning limits

The local server enforces these operational defaults (kept out of the normative API contract):

| Limit | Default | Where |
|---|---|---|
| Open drop-offs | 64 per storage, 256 per server | `internal/dropoff` |
| Open + committing staging bytes | 128 GiB across the server | `internal/dropoff` |
| Concurrent turns | 2 uploads and 2 commits | `internal/dropoff` |
| Received manifest / parts | 16 MiB manifest, 100,000 parts | `internal/swathlist` |
| Received key-index caps | 128 MiB uncompressed, 256 MiB index, 1 GiB key-index cap; 2 read workers | `internal/listingread/received_limits.go` |
| Abandoned staging sweep | Every 10 minutes; 1 hour after last write (`.received-` staging, and `inv_` folders of commits that did not complete) | `internal/service/server_lifetime.go`, `internal/swathlist/staging.go` |

### The copy

A commit copies into a staging folder beside the storage's inventories,
`inventories/STORAGE-ID/.received-SECOND-RANDOM/`. The commit holds the lock file beside
it, `.received-SECOND-RANDOM.lock`, from before the folder exists until it is renamed or
removed. A held lock keeps every sweep away, however long the commit lasts.
[staging.go](../../internal/swathlist/staging.go) ·
[TestSweepLeavesAStagingFolderThatIsHeld](../../internal/swathlist/staging_test.go)

Each file is opened without following a link and read once. Its size and SHA-256
are taken of the bytes copied, so a client that still writes at the drop-off changes
nothing afterwards. [copy.go](../../internal/swathlist/copy.go) ·
[TestTheCopyCheckedIsTheOneRecorded](../../internal/service/inventory_commit_faults_test.go) ·
[TestCopyListingCopiesWhatTheManifestNames](../../internal/swathlist/copy_test.go)

### The order of a commit

Before the answer:

1. Check the storage. Then take the storage's own turn to begin a commit in this process
   (`storageTurns`), held until the answer, so that of the same commit sent many times at once the
   first records it and the others find it. Under the folder's lock, check the handle, then what the
   storage takes, then take a commit turn and the drop-off's lock.
2. Answer a repeat, by the commit key. A handle that is no longer open, or that a commit holds, is looked
   up the same way.
3. Give the inventory its ID, and hold the lock file `.received-SECOND-INVENTORY-ID.lock` in the
   storage's folder, which shows other processes that this one carries the commit.
4. Write the row, `running`, unless the storage has an active inventory.

Then, on a goroutine of the lister, which the request does not end:

5. Sweep what stopped commits to this storage left.
6. Copy the manifest and check it. Only then copy each part and sync it, and sync the folders
   that hold them.
7. Read the rows from the copy, and check them.
8. Publish: write and sync the owner file `INVENTORY-ID.owner`, rename the staging folder to
   `INVENTORY-ID`, and sync the storage's folder, `inventories` and the home.
9. Prepare the use, and complete the row. One transaction writes the result, puts the inventory in
    use, applies retention and deletes the copies past the cap.
10. End the drop-off: rename `state` to `ended`. Remove the files of what the transaction deleted, and
    release the lock file. Close the drop-off, and remove its files.

A commit has no time limit. `cancelInventory` and the server's own stop end it before step 9. One that
does not complete gives back its drop-off, settles the row `failed`, `interrupted` or `canceled`, and clears
its `commit_key`, so the handle can be committed again. A reader that finds the inventory ended waits
until its files and its lock are gone (`InventoryDeletions.settle`).
[Commit](../../internal/storage/inventory_commit.go) ·
[the work](../../internal/storage/inventory_commit_run.go) ·
[TestACommitIsAnsweredWhileItsListingIsRead, TestAClientLeavesDuringACommit and TestACommitThatIsCanceled](../../internal/service/inventory_commit_test.go) ·
[TestAKeptCopyLastsBeforeKeepReturns](../../internal/swathlist/copy_test.go) ·
[TestCommitsAreLogged](../../internal/service/inventory_commit_test.go)

The order protects two things when the server stops. The files are kept and synced before a
row says that they are whole. The row completes, with its commit key, before the drop-off ends, and
whatever opens a drop-off asks the record for that key first (`dropoff.Options.Over`). So no handle
records twice, and none is spent by a commit that recorded nothing. Nothing at the drop-off tells which it
was. The cleanup at the server's start ends the drop-off of a completed inventory, so it is over also when
the inventory is deleted later. One case is left: a server is killed between the two, and a command with no
server deletes the inventory before a server starts again. The handle then records the listing again.

Neither is promised after a loss of power. On Linux and macOS the steps above ask the
system to write files and folders to the disk, and the disk decides. On Windows files
are synced, but folders are not (`syncDirectoryAt` does nothing), so the name of the
inventory's folder can be lost while the row is kept.
[ops_windows.go](../../internal/localfs/ops_windows.go) ·
[What the user does then](../guide/troubleshooting.md#the-inventory-in-use-cannot-be-read)

A listing named by its address has no drop-off and no copy. Before the answer it reads the manifest
alone, for its digest, and looks for the same place and manifest in the record. Only a commit that finds none
takes a commit turn, so a repeat is answered while both are taken. Its work is the checks, then the row with the
versions of the objects read, and the use.
[TestCommitOfALocationKeepsItInPlace, TestNoThirdCommitRuns](../../internal/service/inventory_commit_location_test.go) ·
[TestTheSameCommitTenTimesAtOnce](../../internal/service/inventory_commit_test.go)

### What a crash leaves

A crash here is a server process that stops: the system keeps what it wrote. The table says
nothing of a loss of power. The rename of step 10, for one, is not synced on any system.

| The server stops | What stays | The handle |
|---|---|---|
| Before the row (steps 1 to 3) | A lock file that no process holds | Valid until it expires |
| After the row, before the rename | The row, `running`, a staging folder and lock files that no process holds | Valid until it expires |
| After the rename, before the row completes | The row, `running`, and the folder `INVENTORY-ID` with its owner file | Valid until it expires. A repeat makes another copy |
| After the row completes, before old files are removed | The inventory, and files whose rows retention or the cap deleted | A repeat answers the inventory |

The next reader of a row left `running`, in any process, finds that nothing holds the lock file and settles
it `interrupted` with `process_lost` (`settleUncarriedCommit`).
[TestACommitWhoseServerIsKilled](../../internal/service/inventory_commit_kill_test.go) ·
[TestAServerThatStopsDuringACommit](../../internal/service/inventory_commit_test.go) ·
[TestAnUnfinishedCommittedInventoryIsShown](../../internal/service/inventory_commit_unfinished_test.go) ·
[TestACommitIsHeldUntilItIsReleased](../../internal/swathlist/commit_hold_test.go)

### The sweeps

| What is removed | When |
|---|---|
| Drop-offs that expired or are over, and what a stopped upload left in its turn | At the start of `varve serve` and `varve ui`, every 10 minutes, and behind a reservation or a commit |
| Every drop-off of one storage | By `removeStorage` |
| Staging folders that nobody holds, an hour after the last write in them | At the start, every 10 minutes, before each commit of a drop-off to that storage, and by `removeStorage` |
| `inv_` folders that the record names as a commit to that storage that did not complete, an hour after their owner file was made | At the start, every 10 minutes, before each commit of a drop-off to that storage, and by `removeStorage` |

The sweeps of staging and of `inv_` folders remove nothing that they cannot tell is over
(`InventoryReceiver.givenUp`). The record can be a new one, or an older copy, beside the files of another. So
they leave the whole folder of a storage that the record does not have, and every `inv_` folder that it does
not name. A server logs one warning with how many it left, and another when they change. So these stay too, until
`removeStorage` or by hand: a folder whose row was deleted by a process that was killed before it removed the
files, and one younger than an hour when its storage is removed. `removeStorage` removes whatever is an hour
old in the storage's folder, named or not.

An upload or a commit that runs keeps its drop-off from every cleanup. `removeStorage` then only
ends it, and its files go once the holder has finished. The files of the server's own listings stay
when those fail, as nothing here removes them. A command with no server runs
no timer: its own reservations and commits clean.
[clean.go](../../internal/dropoff/clean.go) ·
[server_lifetime.go](../../internal/service/server_lifetime.go) ·
[TestAServerRemovesWhatIsOver, TestAServerRemovesWhatACommitLeft, TestAServerKeepsFilesThatItsRecordDoesNotKnow](../../internal/service/server_lifetime_test.go) ·
[TestWhichFilesASweepRemoves](../../internal/storage/inventory_sweep_test.go) ·
[TestRemoveStorageRemovesItsDropOffsAlone](../../internal/dropoff/dropoff_test.go) ·
[TestACommitSweepsWhatAStoppedOneStaged](../../internal/service/inventory_send_test.go) ·
[TestSweepAbandonedStagingGoesByTheLastWrite](../../internal/swathlist/staging_test.go)

### What a commit keeps

Putting a listing of origin `client` in use applies retention to that origin alone
(`SettledInventory.Received`), so a listing a client sends never retires one the server made.
A commit of origin `imported` applies none.

Unless the storage's retention is `all`, a commit that ends then deletes the received
inventories not in use past the newest eight completed ones of each origin (`keptUnusedReceived`), also
when its use failed. The newest eight whose commit did not complete are kept beside them, those of an
address among them, so a failed commit never costs a listing. A repeat deletes none, so never the one it answers, and neither does a read that
settles a commit. The files go after the transaction.
[TestRetentionOfListingsSent](../../internal/service/inventory_send_test.go) ·
[TestCommitKeepsEightUnusedOfEachOrigin, TestCommitKeepsEightThatFailed](../../internal/service/inventory_commit_test.go)

The cap of 8 unused copies per origin bounds copies, not bytes, nor completed imports kept in place, nor
anything under retention `all`, which only the disk bounds.

The answer names what a commit or a settled listing deleted (`InventoryRecord.Deleted`). The
process that did it remembers that while it runs (`InventoryDeletions`, one for its lister and
receiver). The record keeps nothing of it, so the answer of another process is null.

### Repeats

The record keeps the SHA-256 of the handle as the row's `commit_key`, and the digest it was
committed with as `committed_manifest_sha256`. A refresh changes neither. Only an active or a completed
row has a `commit_key`.
[TestCommitAgain](../../internal/service/inventory_commit_test.go)

- After a refresh from manifest A to B, sending B makes a second inventory: a digest names no
  inventory, and another handle is another commit.
- A repeat of an address is found by its place and manifest. No repeat changes the inventory, whether it
  is on its way or completed, or tries its use again.
  [TestCommitOfALocationAgain](../../internal/service/inventory_commit_location_test.go)

### How a received listing is read

A copy is read as an import reads a folder, never with the lister's workspace evidence. One
of origin `client` is read as a listing of another machine whatever the binding says. Either
would otherwise open the server's own disk at the other machine's spelling.
[TestAListingOfAnotherMachineIsRead](../../internal/service/inventory_send_test.go)

A whole listing of another machine's Filesystem kept to one filesystem counts as unfiltered,
since the Filesystem is the top of its mount there.

A received listing is opened, at the commit and at every later read
(`InventoryHandleRecord.Received`), within `receivedLimits` and any lower limit of the host's
(`listingread.Options.Datasets`), and its walks and summaries use at most two workers. External and managed
listings take the host's limits alone.

The reads outside the host's limits are listed in
[Reads that wait for admission](packages.md#reads-that-wait-for-admission). All but one of them read
managed listings alone. The range writer (`refresh.Prepare`) also reads a received listing, for the
server's own live refresh of a range in it, and is outside `receivedLimits` too.
[range_version_current.go](../../internal/service/range_version_current.go) ·
[versions.go](../../internal/swathlist/versions.go) ·
[received_limits.go](../../internal/listingread/received_limits.go) ·
[TestReceivedListingIsReadWithinItsLimits](../../internal/listingread/received_limits_test.go)

### Recording a received listing

The receiver keeps or removes a received listing's files by what `InsertCommit` and `SettleCommit`
answer. The comments of [`storage.InventoryReceiveStore`](../../internal/storage/inventory_receive.go)
say which errors are refusals, which leave the outcome open and what false means. A store also
keeps these rules:

- An `INTERNAL` or `UNAVAILABLE` error has no `ErrStorageNotFound` in its chain.
- The answer covers every attempt of the call. A refusal says that no attempt wrote. A row that an
  earlier attempt of the same call committed is answered with true, or with `INTERNAL` or
  `UNAVAILABLE`, never with false or a conflict.
- The store bounds the whole call, the wait for a connection and every attempt included, so that
  its outcome is settled within `swathlist.AbandonedStagingAge` of the files being kept.

After an uncertain `InsertCommit`, the receiver looks for the row by its ID. A row that is there is the
commit's. Otherwise the request is refused with the store's own failure, 503 or 500, and a row that the
record comes to hold later is settled by its next reader.

After an uncertain `SettleCommit`, the receiver reads the row again and tries up to 5 times, a second
apart. When the record cannot be read either, the files and the mark stay: the row reads `running` until a
reader settles it, and the handle is spent.
[TestARowThatIsNotWritten and TestACompletionThatFails](../../internal/service/inventory_commit_faults_test.go) ·
[TestAServerThatStopsDuringACommit](../../internal/service/inventory_commit_test.go)

SQLite makes one attempt, which commits or not before the call returns. Three things
bound the call: the wait for a connection, the wait for the
write lock (its busy timeout, 5 seconds) and the write itself.

## Analyses

`analyzeInventory` answers once the checks that read no listing pass. The analysis then runs on a goroutine
of the lister, one for each storage, and takes no part in the one active listing of a storage. Its status,
progress and result are in the memory of the process that makes it, and the record keeps only the totals
that a completed one stored, all or none. So a restart, or another process, shows `analysis` as null, and
the client asks again. Each has an ID, by which `getInventory` still finds one that ended when another of the
storage has started (`inventoryAnalyses`): for ten minutes after its end, and the newest sixteen.
[How long it is kept](../../api/v1/spec/api/analyzeInventory.md#how-long-it-is-kept) ·
[TestHowLongAnAnalysisIsKept](../../internal/storage/inventory_analysis_test.go).
`cancelInventory` and the server's stop end one that runs.
[inventory_analysis.go](../../internal/storage/inventory_analysis.go) ·
[its tests](../../internal/service/inventory_analysis_test.go)
