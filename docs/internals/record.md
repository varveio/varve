# SQLite record invariants

A registered path is one row keyed by storage and path text. Keep its metadata and
latest observation in the record. Listing entries live in the inventory files.

Before changing persistence, read the
[schema migrations](../../internal/sqlite/migrations/) and the
[fresh-record and constraint tests](../../internal/sqlite/schema_baseline_test.go). To
inspect actual rows, use the [scratch-record procedure](inspect-record.md).

## Rows and their owners

| Tables | Identity and writer |
|---|---|
| `machines`, `record_machine` | An integer key joins a machine to its Filesystems. The singleton selects the record's own machine. Its first Filesystem or a machine edit can create that machine. `addMachine` creates a row for another machine. [Machine writer](../../internal/sqlite/machines.go) |
| `storage_resources` | One Filesystem or Bucket, with optional selected inventory. A Filesystem has a machine and declared and current locators. A Bucket needs a slug and has no mount, marker or volume identity. Adding either storage registers its root. [Filesystem creation](../../internal/sqlite/filesystem_add.go) · [Bucket creation](../../internal/sqlite/bucket_create.go) |
| `cloud_accounts`, `bucket_bindings` | Accounts have separate slugs. A binding relates one storage to its provider, namespace, Bucket name and optional account. Provider settings are JSON. [Account writer](../../internal/sqlite/cloud_accounts.go) |
| `paths` | One registration per `(storage_pk, path)`, including the empty root. Varve's own folder registrations use the same table. `varve_home` identifies a home row created by Varve. `registration_method` says how the path came to be registered: `manual`, or `object_count` and `parent` for a Bucket folder a build registered automatically. [Path writer](../../internal/sqlite/paths.go) · [Own folders](../../internal/sqlite/own_folders.go) |
| `path_tags`, `path_attributes` | Direct metadata uses the composite path key plus metadata key. Attribute values are scalar JSON text. The `varve.inventory_id` attribute identifies the managed inventory folder. [Tag writer](../../internal/sqlite/tags.go) |
| `inventories`, `inventory_handles` | The row records whose the files are (`ownership`), who made the listing (`origin`), the commit that recorded it, attempt, progress and result. The selected handle stores location, manifest digest and listing metadata. Change it together with the storage's selected inventory ID. [Selection](inventory-selection.md) |
| `path_own_classes`, `path_profiles`, `path_pattern_rules` | Stored totals of a Bucket's paths, counted from the inventory in use: own totals by storage class, and one JSON profile of the whole subtree with the summary of its layouts beside it, keyed like direct metadata. A path's own totals are `own_*` columns on its `paths` row. The rules a later build counts layouts against have a table of their own. The profile, layouts and rules are tagged, compressed JSON. [Stored totals](#stored-totals) |

The `paths` observation writers publish in [refresh_path.go](../../internal/sqlite/refresh_path.go), [first_observation.go](../../internal/sqlite/first_observation.go) and [inventory_version.go](../../internal/sqlite/inventory_version.go), and clear observations by removing rows in [paths_relink.go](../../internal/sqlite/paths_relink.go), [paths_unregister.go](../../internal/sqlite/paths_unregister.go) and [storage_remove.go](../../internal/sqlite/storage_remove.go).
The `varve.` tag writers are [own_folders.go](../../internal/sqlite/own_folders.go), [inventory_attempt.go](../../internal/sqlite/inventory_attempt.go), [inventory_use.go](../../internal/sqlite/inventory_use.go), [resources.go](../../internal/sqlite/resources.go) and [machines.go](../../internal/sqlite/machines.go).

Foreign keys are enabled. Deleting a storage cascades to bindings, paths, selected
listing locations and inventories. Deleting a path cascades to its direct metadata.

A machine referenced by a Filesystem or the singleton cannot be deleted. A bound
account cannot be deleted. The selected inventory has a composite foreign key that also
requires it to belong to that storage.
Deleting the selected inventory is refused by that key.

## Stored totals

`varve inventory analyze` (`analyzeInventory`) reads a Bucket's inventory in use
with no transaction open, once, in ranges of consecutive keys read at once,
each in key order: each range keeps the folders open at its key on a stack
and decides each folder when its keys are past, and the folders open where
ranges meet are added up and decided after
([ordered ranges](../../internal/listingread/figures_ordered.go)). It then
writes in one transaction every path's own
totals, its class rows, its profile and its observation, and stamps the
handle with the manifest and the storage's `registration_generation` it
counted for. The
write refuses, writing nothing, when the inventory in use, its manifest on
the inventory or the handle, or the generation differ from what the read
began with, or when the figures are not of every path of the storage.
[Writer](../../internal/sqlite/figures.go) · [Builder](../../internal/usage/figures.go)

Triggers on `paths` increment `registration_generation` on every insert and
delete. A writer that registers or unregisters a Bucket's path while its
figures are complete keeps them exact and stamps the handle with the
generation it leaves, in its transaction. Registering reads first, with no
transaction open, the keys at or under the new path in key order
([the read](../../internal/storage/figures_register.go)): its own totals,
profile, layouts and rules, and the own totals of the registered paths
under it. The write checks those against the record, gives the path its
figures, and takes its own objects from the nearest registered path above
it that has own totals (`usage.SubtractOwn`). `own_newest_files`, the own
files at the newest time, tells whether that time stays; where it cannot
tell, the read is of that path's keys instead, when it holds at most
`storage.ScanFileLimit` objects. Otherwise, and where the listing cannot be
read, the new path is registered with no own totals and its objects stay
with the path above: a registered path with no own totals under a complete
stamp is such a path, and readers leave it out (it adds nothing to grouped
totals; a usage report of a scope that holds it is not answered from the
figures). Unregistering, and each path a relink removes, gives its own
totals to the nearest path above that has them (`usage.AddOwn`). A record
that disagrees with the read leaves the stamp behind, as before.
[Registration and removal](../../internal/sqlite/figures_registration.go) ·
[TestRegistrationsKeepFiguresOfAFreshCount](../../internal/storage/figures_register_test.go)

A registration leaves the new path with no own totals, and keeps the
stamp, in these cases: the listing cannot be read by this server; a
registered path under it gained or lost own totals during the read; the
newest time left above is not told and the path above holds more than
`storage.ScanFileLimit` objects; or the path above counted a storage
class at another minimum, as after a change of the price list. A
registered path under the new one with no own totals stays so, and its
objects count as the new path's own (`FiguresSource.Uncounted`). Where
the read and the record disagree on the same objects
(`usage.OwnInconsistent`), the write leaves the stamp behind. An
unregistration or a relink that cannot fold a path's own totals into the
path above (`foldOwn`), because a class of the two was counted at another
minimum, also leaves the stamp behind.
[registrationFigures and readHolder](../../internal/storage/figures_register.go) ·
[publishRegistration and foldOwn](../../internal/sqlite/figures_registration.go) ·
[TestGroupsCountAPathWithNoFiguresAboveIt](../../internal/service/figures_refresh_test.go)

A batch gives each new path the figures that registering its items one at
a time, in order, gives. A new path whose read an earlier new path of the
batch changes, because that path is above or under it or under the path
above it with own totals, is written with no own totals. Once the batch is
written, its figures are read against the stored totals the paths before
it left, with the later new paths, still without own totals, left out, and
published in a write of their own, in the batch's order. Every other new
path is read before the batch, against the totals no earlier path of it
changes. A path whose read or publication fails keeps no own totals, as a
registration does.
[batchFigures and publishFiguresAfter](../../internal/storage/path_batch.go) ·
[TestStepsKeepFiguresOfAFreshCount](../../internal/service/figures_sequence_test.go)

Replacing the handle, or clearing it, clears every stored total of the
storage. A new version of the inventory in use that a refresh of a
Bucket's folder wrote keeps them complete: the refresh asks the version's
preparation to count the folder's keys in the old version and the new one
([count](../../internal/listingread/range_version_figures.go)), and the write
of the version checks the old counts against the record, gives each
registered path under the folder its own totals and profile, replaces
the holder's part with `usage.ReplaceOwn`, deletes the profiles above the
folder, carries the others to the new manifest and stamps it
([keepVersionFigures](../../internal/sqlite/figures_registration.go)).
Where it cannot, the version clears the figures of the paths at, under
and above the folder, carries the profiles it leaves to its manifest, and
clears the stamp. It cannot when the range could not be counted, when
the record disagrees with the count of the range as it was, when the
version also lists the folder holding the refreshed path again
(`ReplacedHolder`), or when the holder above the folder could not tell
its newest time. A version that does not keep the other paths' figures
(`KeepsOthers`), as when it judges the inventory's coverage otherwise
than the record, clears every stored total of the storage.

Where giving a registered path of the range with no own totals its own
would leave the holder unable to tell its newest time, the version first
withholds them (`WithheldGains`): each such path with no path of the
range with own totals above it keeps none, and the holder keeps its
objects. Only if the holder still cannot tell its newest time does the
version clear the figures.
[keepVersionFigures](../../internal/sqlite/figures_registration.go) · [WithheldGains](../../internal/storage/figures_version.go) ·
[TestRefreshGivesFiguresToAPathWithNone](../../internal/service/figures_refresh_test.go)

With its rules of automatic registration, the build counts the folders
above manual registrations, and keeps every folder of at least a number of
objects as it decides it. It then decides which folders to register and
which automatic registrations to remove, each rule only its own, and which
to move to the other rule's method
([the rules](../../internal/storage/figures_automatic.go)), and gives the
own objects of each path it does not keep to the nearest path above it
that stays, with no second read. The write that publishes
the figures first moves, removes and inserts those rows, each move and
removal only while the row still has the method the build planned
against, then stamps the handle with the generation the triggers leave
after them. A metadata write on an automatic row sets
`registration_method` to `manual` by trigger, and another build moves a
row to its own rule, each in its own transaction; neither moves the
generation, which is why the move and the removal are conditional. A
removal, or a move of a row another build moved, that finds the row
changed refuses the whole publication.

A stored row is valid while it exists. To know that the figures of a Bucket
are complete, read in one snapshot that:

- the storage has an inventory in use, and its handle's `manifest_sha256`
  equals the inventory's;
- the handle's `figures_manifest_sha256` and `profiles_manifest_sha256`
  equal its `manifest_sha256`;
- the handle's `figures_registration_generation` equals the storage's
  `registration_generation`.

Every profile's `inventory_id` then names the inventory in use. The
handle's `profiles_manifest_sha256`, not the profile's row, names the
manifest whose keys every stored profile of the storage holds: a reader
serves a profile, complete or not, only while it names the inventory in
use and that column equals the handle's `manifest_sha256`. Every writer
stores a profile at the handle's manifest. A new version carries the
profiles it leaves by moving that column with the handle's
`manifest_sha256`, one row in the transaction that publishes the version,
whatever the number of profiles, and only from the version it replaces:
otherwise it deletes them. Every other change of the inventory in use or
of its version deletes them and sets the column to null, and only a
build, which replaces them all, sets it otherwise. Billable bytes, in `path_own_classes` and in a
profile's classes, hold at the `minimum_bytes` beside them: price them only
when it equals the class minimum of the Bucket's current price list, which
a change of its settings can move without clearing anything.

The build also stores each path's patterns, the summary `getPathPatterns`
answers from, in the `patterns` column of its profile's row, so that every
writer that deletes a profile or carries it to a new version does the same
to them. The rules it learned or counted by go to `path_pattern_rules`,
which a build replaces whole: a later build reads them to count patterns
exactly. They are build input, neither summed nor displayed, and belong to
the path rather than to an inventory, as counting against them is exact
whatever listing they came from; only unregistering the path removes them.
Keeping them apart keeps the profile rows, which every stored usage read
loads, to what is displayed. A count against rules runs on the build's
ranges and merges them, the same whatever the ranges.
[Patterns in a build](../../internal/storage/figures_patterns.go) ·
[Stored pattern encoding](../../internal/storage/stored_patterns.go) ·
[pathshape](https://github.com/varveio/pathshape) ·
[TestStoredPatternsAnswerPathPatterns](../../internal/service/figures_patterns_test.go) ·
[testStoredPatterns, a rule of the record conformance suite](../../internal/testrecord/registration_figures.go)

The `profile` and `patterns` columns of `path_profiles` and the `rules`
column of `path_pattern_rules` are BLOBs of tagged JSON. The first byte
is the format: `0x00` for the JSON as it is, `0x01` for the JSON as one
zstd frame. Varve compresses a value unless it is under 128 bytes or
compression does not shrink it. A `CHECK` constraint lets SQLite refuse
a value of another format, but only Varve checks the JSON: before
compressing, it refuses a value that is not one JSON object. A read
refuses an unknown format byte, a damaged frame or JSON over 16 MiB.
The writer compresses before it opens its transaction.
[Encoding](../../internal/sqlite/stored_json.go) ·
[TestStoredJSONRefusesAnUnknownOrCorruptValue](../../internal/sqlite/stored_json_test.go) ·
[Read one row](inspect-record.md#read-a-stored-profile)

A Filesystem has no stored totals: a hard link can make a file the own file
of a path in another branch, which a count by key does not follow.

Readers take stored totals as absent unless the stamp matches. A usage
report of the root or a registered path reads them, and where they do not
answer it reads the listing only where that read takes at most
`explore.UsageReadLimit` rows, by the record's count (`StoredFigures.files`)
or the inventory's key index (`usageReadRows`). Above it, a path that is
not registered is answered whole from the entry for it among the child
folders of the profile above (`StoredFigures.child`,
`usage.FromStoredChild`). Grouped totals read the own totals and class
rows; a profile of another `profile_version` counts as absent. A usage
report from stored totals reads them, the paths and the inventory in use
in one snapshot. Every usage report, a machine's too, gives the figures
and the coverage of one version of each inventory. Where the inventory or
its version moved between its reads, it reads again, up to
`summarizeAttempts`, three reads in all, and then answers `UNAVAILABLE`.
A version published after the listing is open changes nothing, with one
exception. A report that counts no file looks up the path's own entry
next, and reads again if the first version's manifest is gone by then. A
read of the listing takes each folder it holds from one budget
(`Request.FolderLimit`), and each worker's tally of a folder takes one,
so one folder read by several workers counts more than once.
[Summarize](../../internal/explore/usage_summary.go) ·
[folderBudget](../../internal/usage/folders.go)
[Usage from stored totals](../../internal/explore/stored_usage.go) ·
[Answer](../../internal/usage/stored.go) ·
[Reader](../../internal/sqlite/stored_figures.go)

## Identities that must survive a rewrite

The integer primary keys stay inside the database. Public IDs store a 12-byte payload.

Its first four bytes encode Unix seconds and the remaining eight come from the random
source. The type comes from the table or storage kind.
[ID encoding](../../internal/extid/extid.go)

A re-registration must get a fresh `registration_pk` even when its path and timestamp
match the old row. It is the registration key that batch receipts and observation
claims compare. A cursor whose page ends at a path longer than 1024 bytes carries
the key and the path's digest in place of the path, encrypted under a key derived
from the server's cursor key, so that it can be sent back. Preserve the `sqlite_sequence` high-water mark if you copy or
rebuild `paths`. Otherwise a receipt could take a replacement's metadata, or an
observation claim could write into a replacement registration.
[testObservationClaim and testObservationPublishFences, rules of the record conformance suite](../../internal/testrecord/observations.go) ·
[TestNonAtomicBatchReceiptFencesReplacement](../../internal/sqlite/registration_batch_test.go)

Machine names and storage slugs share one namespace for target resolution. Insert and
update triggers also prevent reuse of a machine ID payload by a storage or vice versa.
Filesystems may lack a slug.

Slug spelling and reserved names are checked in Go. Renaming a storage or machine
updates Varve's corresponding folder tags in the same transaction.
[Slug checks](../../internal/storage/service.go) ·
[Storage updates](../../internal/sqlite/resources.go) ·
[Machine renames](../../internal/sqlite/machines.go)

## Constraints across fields

- The thirteen domain tables are `STRICT`. A lossless conversion is allowed. Counts and byte figures are nonnegative, and a recorded Filesystem total capacity must be positive. The handle's three capacity figures and their timestamp are present together.
- A path with an observation has a kind, source, time, coverage and five exclusion counts. Entry and subtree fields depend on the kind. Disk entry allocation belongs to files and subtree allocation to directories. Live files and directories require length. A directory or prefix requires a count. An object that is also a prefix has both entry and subtree facts.
- A path with no observation has no figures. An absent path has full coverage and no sizes. Preserve the omission counts beside a known sum. A positive `unread_entries_only` requires truncated coverage.
- Inventory observations record the inventory ID and run digest. A live observation written into an inventory version uses a separate ID and digest pair. Neither provenance ID has a foreign key, so deleting the source inventory leaves the observation intelligible. [Provenance tests](../../internal/sqlite/path_provenance_test.go)
- Tags require a nonempty key and value. Attributes require a nonempty key and a JSON string, number or boolean. Application-level size and number checks still apply. Machine and cloud-account tags are JSON objects. [Attribute validation](../../internal/storage/attributes.go)
- An inventory result's coverage, end and manifest digest are present together. An external or received inventory requires an import time and digest. An external one requires a location; a received one has none, its files being in its folder of the home. `imported_from` belongs to origin `imported` alone. Only these two can match by name alone. Only an external inventory has a snapshot. A non-imported attempt requires a request time, attempt number and auth mode. Internal phases refine only active statuses.
- Unique indexes protect storage slugs, machine mount points, the boot volume group per machine, Bucket identity and provider account identity. Only one inventory per storage may be active. An inventory with a location is unique by storage, location and manifest, and a received inventory by storage and `commit_key`, the SHA-256 of its handle ([Repeats](inventories.md#repeats)).
- A Filesystem of another machine keeps its path as a `file:` locator in that machine's form, by how the path begins and not by the server's system: `file:///D:/data` for `D:\data`, `file://nas/lab/data` for `\\NAS\Lab\data`, and `file:///C%3A/x` for a POSIX `/C:/x`. `current_locator` folds the case of a share's server and share and identifies the disk; `declared_locator` keeps the case given first, which is answered. [machine_path.go](../../internal/storagepath/machine_path.go) · [Path rules](../../api/v1/spec/api/addStorage.md#the-path-on-another-machine)

## Opening and changing the schema

Check the application ID (`0x56525631`) and supported schema version before writing an
existing record. Goose records the migration version in `goose_db_version`. An open
that is not read-only applies the migrations an older record lacks, under the
migration lock, and the command reports the upgrade. Refuse a newer version, and
in a read-only open any other version. Preserve the existing file on refusal.

A migration marked `NO TRANSACTION` commits its changes in one transaction of its
own, and goose writes the version row after that commit. A crash between the two
leaves an upgraded record that still says the old version, and the next open
applies the migration again, which is why each migration must be safe to apply
again.

A server of an earlier release still running on the record keeps answering once
the record is upgraded, and its writes do not follow the new schema's rules: its
registration of a path that an analysis registered automatically leaves the path
automatic, so a later analysis can remove it. Stop it before the first open of
the new release.

Use the adapter's fixed UTC text format so timestamp comparisons retain subsecond
order. Every instant reaches the adapter cut to the microsecond
([storage.Instant](../../internal/storage/instant.go)). A record written by an earlier
release holds nanoseconds; the adapter reads, compares and answers them as stored, and
the fixed width keeps them in order with the newer ones. So an old observation at
`.123456789` reads as later than a new read cut to `.123456000`, though the new read's
clock gave `.123456900`. [Schema checks](../../internal/sqlite/open_schema.go) ·
[Timestamp writer](../../internal/sqlite/repository.go) ·
[Open refusal tests](../../internal/sqlite/open_existing_refusal_test.go)

For a schema change, add a numbered migration. Edit the
[SQL queries](../../internal/sqlite/queries/) and regenerate sqlc output when the
inputs change.

The adapter enforces that a selected inventory is completed and that the handle agrees
with it. A schema change must preserve that transaction as well as the foreign keys.
