# Publishing a path observation

A refresh may finish reading before another writer commits. Compare the read with the
registrations **inside the write transaction**.

Use the time the walk ended, even if publication happened much later. Start with
[PathRead.Settle](../../internal/storage/refresh_path.go), the
[SQLite writer](../../internal/sqlite/refresh_path.go) and
[TestRefreshPathWritesEveryObservationOrNone](../../internal/service/refresh_path_test.go).

## What the reader passes to the writer

The reader supplies `PathRead`. It carries the read window, the paths captured at the
start, what it found and where it could not establish absence. An inventory read
identifies the inventory and its manifest.

A live read carries separate provenance if it produced a new inventory version. See
[refresh sources](refresh-sources.md).

`Settle` takes the registered rows in byte order. It builds publications and counts in
memory before writing any observation. The SQL update replaces each observation as a
unit and increments its generation up to the signed 64-bit ceiling.

Returning an error rolls back all writes. See the
[publication query](../../internal/sqlite/queries/refresh.sql).

## What evidence permits a write

The first applicable row in `settleOne` decides the outcome. A missed path and a
measured empty directory need different evidence. The
[publication rules](../../api/v1/spec/api/refreshPath-publication.md#publication-rules)
give five rules. The table adds the code's row for an uncaptured path.

| Evidence, in code order | Effect on the registered row |
|---|---|
| Stored observation ends strictly after the read | Keep it, even if the read found the path. |
| Read found the path | Replace the observation and stamp it with the read's end and provenance. Equal end times allow replacement. |
| Miss with a gap in the read or a blocked path | Keep the old observation, if any. The read cannot prove absence. |
| Complete miss at a path outside the captured set | Ask the caller to read the late registration. |
| Captured miss, registered at or after the start | Keep the row's observation. The path may have appeared after the reader passed. |
| Remaining captured miss | Write a full `absent` observation. |

With `require_full`, count truncated replacements and paths kept as `not_reached`
before allowing any write. A path kept as `superseded` or `registered_later` does not fail that check; an uncaptured path kept as `not_reached` on the last attempt does.

When the named path's `full` observation is replaced by a `truncated` one, the answer reports when the full one ended in `replaced_full_observed_at`.
The reply counts every unchanged path and names at most twenty.
[TestSettleAppliesTheFirstRuleThatHolds and TestSettleNamesTheFullReadingATruncatedOneReplaces](../../internal/storage/refresh_path_test.go)

## When registrations change during a read

Suppose a refresh captures the paths under a folder at 10:00. Someone registers a child
at 10:01, before the writer settles the read. A timestamp alone cannot distinguish a
captured miss from a path the observer was never asked to measure.

Keep the captured set until settlement.

An ordinary refresh retries within its live deadline, up to three reads in all.

On its last attempt it can keep an uncaptured descendant as `not_reached`. A named
refresh retries against the named listing.

Activation instead reads newly registered paths from the same inventory outside the
transaction and retries. After three such reads it gathers late paths inside the
transaction to finish. See the
[refresh loop](../../internal/storage/refresh_path_read.go),
[named reader](../../internal/storage/refresh_named.go) and
[activation loop](../../internal/sqlite/inventory_use.go).

Two interleaving tests exercise those different outcomes.
[TestRefreshPathReadsAPathRegisteredWhileItReads](../../internal/service/refresh_path_test.go)
·
[TestUseInventoryReadsAPathRegisteredAfterItsReadWasPrepared](../../internal/sqlite/inventory_use_tx_test.go)

## Fences specific to the source

| Publisher | Checks and writes that belong together |
|---|---|
| Named inventory | Recheck completion, storage, scope and manifest before publishing. A change of selection alone cannot invalidate a named read. [Named publication](../../internal/sqlite/refresh_named.go) |
| Activation | Publish the selection, handle, in-use marks and observations in scope together. Keep a newer observation even when changing the selection. Clearing the selection preserves observations. If that inventory is still selected at the transaction check, the writer makes no selection change. [Activation](../../internal/sqlite/inventory_use.go) · [TestUseInventoryKeepsANewerObservation](../../internal/sqlite/inventory_use_tx_test.go) |
| Managed folder version | Compare the expected inventory and version. Publish the new version, the observations under the target and the registered ancestors, including the root, together. Keep newer ancestor observations. Discard an unpublished version before retrying. [Version writer](../../internal/sqlite/inventory_version.go) · [Version tests](../../internal/service/inventory_version_test.go) |

An eligible unregistered folder publishes only through a version of the inventory in use.
It never becomes an observation-only success. A walk that went on past places it could
not read publishes when the version accounts for every entry the tally left out
(`refresh.Request.AllowUnread`). Each must be a recorded place or, past Swath's bound,
part of an exact count. `rangePrepare.recordsLeftOut` decides this. A file the tally
could not size or identify counts among unread entries but is recorded nowhere, so
such a read is refused. `require_full` asks for no such version
(`storage.CaptureFolder`): Swath records only nested mounts
(`refresh.Request.AllowOtherDevice`), which are no shortfall, so a folder whose only
extra is a nested mount still publishes. Past any other place it refuses the walk
before it writes a file, and `Settle` then refuses the read. A registered path the
walk cannot reach, such as one below a nested mount, also refuses a strict read. When
the lookups find one, the capture hands Swath no walk (`localfs.ErrUnreachedPath`), and
`refreshUnregistered` settles the read before it asks for a version. A path registered
there while the walk runs is found only by that settlement, after Swath has written
the version's parts and manifest. They stay unnamed, so the inventory in use does not
change, and they are removed with the inventory. So does a read that left out anything else, such as a
figure the hard-link limit stopped. A Bucket prefix never takes a partial version.

A registered path inside a folder that can be searched but not listed is found by its
lookup, though the walk cannot reach it (`observation.TargetResult.Unwalked`). When the
read of an unregistered folder left something out, `PathRead.walkedOnly` drops such a
path from the read, before the `require_full` refusal and before the version. The path
then keeps its observation, `not_reached`, and the refusal counts it so.
[TestUnregisteredFolderKeepsAPathItCouldLookUpButNotList](../../internal/service/unregistered_partial_unix_test.go)
[TestUnregisteredFolderPublishesWhatItCouldRead](../../internal/service/unregistered_partial_unix_test.go)

The anchor gains no registration and contributes to neither settlement count. The
answer carries the read's own coverage, unread count and exclusions of it
(`PathRefreshResult.FolderRead`) and names none of the places. See the
[unregistered-folder checks](../../api/v1/spec/api/refreshPath-unregistered-folder.md).

The response's counts and `observed_at` describe settlement. The server reads the
`registration` for the response after commit. A later read of the same row can
therefore see another writer's observation.
[Refresh response](../../internal/server/refresh.go)

## A refresh made on the client

A disk of another machine is read by the client there, never by the
server, and so is a Bucket read by the client when the command reaches a
server at an endpoint. `beginPathRefresh` answers a refresh plan: the
read's start by the server's clock, the planned paths, and an optional
`inventory_base` when the inventory in use can take a version, signed with
an in-memory key of the server handler, derived for each record a handler
serves from the record's cursor secret. When the client walks against an
`inventory_base`, it stages `patch.json` and its parts at an `upload`
drop-off reserved with `plan_token` (`reserveDropOff`, `uploadDropOffFile`).
`completePathRefresh` checks the plan token, results, and optional drop-off
`handle` and `patch_manifest_digest`, applies the patch through Swath's
`PatchFiles` source over the drop-off's held `files` folder, and publishes
the observations and new inventory version in one transaction. Client
completions keep observations dated strictly after `started_at`, except that a
new version replaces observations naming that same inventory.

A path registered since the plan is `PATH_REFRESH_CONFLICT`, and the
client reads again, keeping it on its third read. A plan publishes once.
A completion holds it from its check on, and gives it back when nothing
was published (`storage.PublicationNotPublished`): on a refusal, or a
failure or panic before the store was called to publish. A publication
that may have committed (`storage.PublicationUncertain` — e.g. `INTERNAL`,
`UNAVAILABLE`, an unclassified error, or a panic inside publication)
leaves the plan spent: the same completion sent again is
`PATH_REFRESH_CONFLICT` with the reason `plan_used`, and the client
refreshes from a new plan. The in-memory plan table keeps at most
`maxUsedPlans = 262,144` used plans per handler; once full, a plan
expiring at or before the earliest tracked expiry is rejected without
evicting a newer entry, and a newer plan evicts the earliest expiry and
advances the floor.
[refresh_path_client.go](../../internal/storage/refresh_path_client.go) ·
[path_refresh_plan.go](../../internal/server/path_refresh_plan.go) ·
[plan_uses.go](../../internal/server/plan_uses.go) ·
[TestAPlanWhosePublicationFailedIsSpentUnlessTheStoreRefusedIt](../../internal/server/plan_uses_test.go) ·
[client_refresh.go](../../internal/cli/client_refresh.go) ·
[client_disk.go](../../internal/cli/client_disk.go) ·
[TestPathRefreshRefusesAPathRegisteredWhileItRead](../../internal/server/path_refresh_plan_test.go) ·
[TestReadOnClientReadsAgainAfterARegistration](../../internal/cli/client_refresh_test.go) ·
[TestReadOnClientPublishesObservationsAndNotesInventoryNotUpdated](../../internal/cli/client_refresh_inventory_test.go)

The client reads such a storage through `clientReader`: the disk
(`clientDisk`), whose read requires the root it opens to be the directory
it checked (`localfs.BoundSource.RequireRoot`) and rechecks the mount
after; or the Bucket (`clientBucket`), read through the observer the
server reads a Bucket with. The executable hands the command line
`listingread.OpenLiveBucket` as `cli.Runners.OpenBucket`. Before an S3 Bucket
is read in the command's process, `swathlist.IgnoreEndpointEnvironment`
keeps `AWS_ENDPOINT_URL` out of it, as a listing child's environment
keeps it out.
[client_bucket.go](../../internal/cli/client_bucket.go) ·
[bucket_client.go](../../internal/listingread/bucket_client.go) ·
[TestBucketReadOnClient](../../internal/cli/client_bucket_test.go)

The server learns where it stands from `storage.Placement`: `varve serve`
sets `ClientsRead`, and then refuses to read a Bucket read by the client. The
server of the command's own process and `varve ui`'s are that client, and
read it as any Bucket. Two checks bind the reader. `CheckClientRead`
refuses a read or a listing that a client sends of a Bucket the server
reads. `Placement.CheckServerRead` refuses a read the server would make of
a Bucket read by the client: `Refresher.refreshLive`, the lister's
`readPlace`, and every live read of `explore` (`checkLiveBucket`). The
first measurement of `registerPath` is skipped instead, and `addStorage`
refuses the location lookup, also for a Bucket already recorded so.
`Service.CheckListingRead` refuses a listing kept in place inside such a
Bucket, at its import and before each later read of it.
`updateStorage` refuses to give the clients a Bucket the server is listing.
[TestServerRefusesToReadABucketItsClientsRead](../../internal/storage/bucket_reader_test.go) ·
[TestServedBucketReadByTheClientIsNotReadOnRequest](../../internal/server/bucket_reader_test.go) ·
[TestBucketReaderGovernsClientReads](../../internal/server/bucket_reader_test.go)
