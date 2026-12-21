# Inputs to a refresh

Identify the writer before changing how a path is measured. Registration reads one path
after its metadata commits.

A non-root refresh can serve many registrations from one walk. A root refresh hands the
work to the inventory lister. These paths meet at different points in
[refresh publication](refresh-publication.md).

## Which paths reach the observer

| Entry point | Input to the read |
|---|---|
| [Root refresh](../../internal/server/refresh_root.go) | Start or join a whole-storage listing. The HTTP request performs no walk. Activation of the completed listing settles the root and the registered paths below it. |
| [Non-root refresh](../../internal/storage/refresh_path_read.go) | Capture the named registration and registered descendants. The selected source must pass its checks. Do not fall back after refusal. A live read that produces a version also needs figures for registered ancestors. |
| [Refresh from a named listing](../../internal/storage/refresh_named.go) | Read the named Filesystem listing independently of the inventory in use. A named refresh refuses a Bucket. At the anchor of a scoped Filesystem listing, supply the folder's figures from the result. |
| [Inventory activation](../../internal/storage/inventory_use.go) | Prepare figures for the listing's scope. A whole listing includes the root. An imported prefix can have an unregistered anchor. |
| [Registration](../../internal/storage/registration_observation_source.go) | Try the inventory in use for the named path alone. If it supplies no observation, recheck the attachment before a permitted live read. |

The request member checks and their precedence belong to the
[source selection](../../api/v1/spec/api/refreshPath-source.md) and
[named listing](../../api/v1/spec/api/refreshPath-named-listing.md) specifications.
Keep the root dispatch ahead of the ordinary path reader.
[TestRefreshRootStartsAndJoinsListing](../../internal/server/refresh_root_test.go)

## Read windows and gaps

A live read without results, without a meaningful result for the target, or with
truncated target coverage cannot prove a missed path absent.

For a live walk, `readWindow` uses the earliest start and latest end reported by the
observer. If either endpoint is missing, use both times sampled around the observer.
The end of a stopped walk still dates its results.
[TestRefreshPathEndsWhenItsWalkEnded](../../internal/service/refresh_path_test.go)

Inventory reads use the listing's start and finish. The selected reader checks
completion, both times and a readable handle with the expected ID. For a selected
inventory, missing coverage or coverage other than full signals a gap.

For a named listing, use the readable result's coverage. A missing result cannot pass
the named reader's usability check. See the
[inventory record decoder](../../internal/sqlite/inventory_record.go).

Keep evidence about *where* a managed Filesystem walk stopped. A verified folder on
another device counts as an exclusion for its parent. It causes no shortfall.

A missed path beneath it stays blocked against an absence finding. An unlocated unread
count qualifies every found path. A tally that hits its hard-link limit can truncate
directory figures too.

A whole-Filesystem listing that reached the end of its scope records where each unread
entry lies, other-device places included, unless they passed Swath's bound
(`reader.Coverage.Located`). When the inventory's only shortfall is those entries
(`UnreadEntriesOnly`), readers answer per path: `folderUnread` counts the places at or
under an `ls` page or `du` scope, `markPlaces` gives a place's own row its issue,
and `localfs.Inventory.Gaps` counts them per found path (`withUnread`, gated the same
way). Group totals stay inventory-wide: a file a group counts may have another name in
an unread place, where a deeper registration would own it. `versionUnread` counts a
located listing with refreshed ranges by its places, former mounts included, that the
ranges do not hold whole (`coversSubtree`): a refresh below a place restates its row
alone. `swathsource.HeldMounts` adds the listing's other-device places that no range
touches. A listing that is not located, or a scoped one, keeps the inventory-wide rule.
[TestLocatedListingIsTruncatedOnlyWhereAPlaceLies](../../internal/service/inventory_located_unix_test.go)

A refresh of a folder that holds the listing's own output folder (`ownOutputFolders`) is
admitted by Swath, which skips that folder in its walk and records the walked range in
pieces around it. `replacedIn` takes those pieces as the walked folder's, `versionUnread`
and `rangePrepare.recordsLeftOut` count a read's places, and its count past the bound,
once, and `listedPlaces` treats the folder as read again. `FolderCapture.LeftOut` marks a
registered path in it as not reached by design (`markLeftOut`,
`PathRead.LeftOutByDesign`): it keeps what it had and never makes `require_full` refuse.
[TestUnregisteredFolderHoldingVarvesHome](../../internal/service/refresh_own_folder_unix_test.go)

A partial refresh of an unregistered folder records where its unread entries lie, or,
past Swath's bound, how many. For a listing that is not located, `versionUnread` counts
them with the listing's own count, which locates nothing. The count is not exact when a range's count is gone, when a
range records a count alone, or when the listing counted entries and a range records
places, nested mounts included: that read may have met entries the listing counted.
Then no figure carries `unread_entries_only`. For a version with a range that records
places, nested mounts included (`reader.RefreshedRange.Partial`),
`localfs.Inventory.Gaps` asks Swath's range-aware `view.Inventory.Gaps` for each found
path. A version with no such range truncates every path for the listing's count, as a
fresh listing does. A path is truncated, with the version's count as its `io_error`, when a recorded
place bears on it within the range that records it, or when it reads keys known only by a
count. A later read that restated the keys under a place proves them. Readers that do
not ask where, and scoped reads, see the version's count through `unreadEntries` and
truncate everywhere. A Bucket listing with any unread entry is refused at admission.

Swath also records a nested mount that a partial refresh met among a range's places, as
`other_device`. It is no gap. `versionUnread` and `rangePrepare.recordsLeftOut` skip it.
`swathsource.OpenInventory` returns a view whose `Walk` and `Gaps` leave such places out.
The mount's own row, with its device, stops a reader there, as in an initial listing.
A range that records its places by count alone is a gap even when the count is 0,
places that were all nested mounts: it records no mount key, so after a later read
clips it nothing shows that a mount still stands where it was. A
live walk hands the place on before the mount's entry. `refreshPlans.walk` counts it only
when no entry came, so the mount counts once, in `nested_mount`.
[TestOpenedInventoryKeepsNestedMountsOutOfItsGaps](../../internal/swathsource/nested_mount_test.go)
[TestObserveInventoryLocatedUnreadTruncatesOnlyThePathsTheyBearOn](../../internal/localfs/observe_inventory_test.go)

If an external listing has incomplete coverage, the reader conservatively truncates
every found path. Apply the same distinction to named reads and paths added during
activation. [Inventory observer](../../internal/localfs/observe_inventory.go) ·
[TestNamedManagedInventoryKeepsSiblingCoverage](../../internal/storage/refresh_inventory_left_out_test.go)

## Registration's first observation

A new registration normally requests figures. A repeat must request refresh explicitly
to replace an observation. Skip the root.

A batch item needs an explicit refresh request for live access. Managed-folder
settlement can also ask for a first observation after commit. Suppressing the
observation still leaves the local new-path spelling and symlink checks in place.
[Registration rules](../../api/v1/spec/api/registerPath.md) ·
[Batch rules](../../api/v1/spec/api/applyPathBatch.md) · [Target checks](targets.md)

Claim the registration and its attached handle in one read transaction. Measure outside
that transaction. The conditional update checks the registration key, generation and
attachment. The claim asks for the registration key the write's own transaction read,
never a registration time, which a replacement can share. A claim that names no key
asks for the key its first claim found on every retry.

An explicit repeat also checks observation time. A repeat that finds an older inventory
figure skips publication and does no live walk. Rechecking a changed attachment must
neither extend the five-second live deadline nor overwrite an intervening refresh.
[Claim and publication](../../internal/sqlite/first_observation.go) ·
[Conditional update](../../internal/sqlite/queries/refresh.sql)

A complete live miss can establish absence directly. A live miss before the reader
reaches the path fails as incomplete. The metadata write has already committed.

- Inventory preference and live fallback share one fixture. [TestRegistrationTakesTheInventoryFiguresWhateverThePreference and TestRegistrationReadsLiveWhereNoInventoryHasThePath](../../internal/service/registration_figures_test.go)
- Scope and root handling have separate guards. [TestRegistrationObservesThePathAlone](../../internal/storage/refresh_registration_test.go) · [TestRepeatRootRegistrationSkipsObservation](../../internal/server/paths_first_observation_test.go)
- The repeat case checks the stored timestamp after the request. [TestRepeatRegistrationKeepsNewerLiveObservation](../../internal/service/registration_refresh_test.go)
