# SQLite record invariants

A registered path is one row in `paths`, identified externally by `(storage_pk, path)` and internally by its surrogate integer key `path_pk`. Keep its written metadata, latest observation and Bucket stored figures in the record. Listing entries live in the inventory files.

Before changing persistence, read the
[v0.5 schema baseline](../../internal/sqlite/migrations/00001_schema.sql) and the
[fresh-record and constraint tests](../../internal/sqlite/schema_baseline_test.go). To
inspect actual rows, use the [scratch-record procedure](inspect-record.md).

## Rows and their owners

| Tables | Identity and writer |
|---|---|
| `machines`, `record_machine` | An integer key joins a machine to its Filesystems. The singleton selects the record's own machine. Its first Filesystem or a machine edit can create that machine. `addMachine` creates a row for another machine. [Machine writer](../../internal/sqlite/machines.go) |
| `storages` | One storage: a Filesystem of a machine, a remote Filesystem or a Bucket (`kind`), with container-level JSON `attributes` (`'{}'` by default). Adding one registers its root. [What a storage row holds](#storages) · [Filesystem creation](../../internal/sqlite/filesystem_add.go) · [Remote Filesystem creation](../../internal/sqlite/remote_filesystem_add.go) · [Bucket creation](../../internal/sqlite/bucket_create.go) |
| `cloud_accounts` | An account of a cloud provider with its own slug, which a Bucket can belong to. What the client reads with it lives in JSON `account_settings`. [Account writer](../../internal/sqlite/cloud_accounts.go) |
| `inventories`, `inventory_selections` | An inventory row records `inventory_id` (12 bytes), whose the files are (`ownership`), who made the listing (`origin`), `commit_key`, `report_format`, `hierarchical_namespace`, attempt metadata and result, and, once it was in use, when its manifest was published and the space of its Filesystem. `inventory_selections` selects the inventory in use by composite `(storage_pk, inventory_pk, manifest_sha256)` with no circular foreign key on `storages`, and holds `figures_*`, `profiles_manifest_sha256` and `observation_lineage_sha256`. [Selection](inventory-selection.md) |
| `paths` | One registration per `(storage_pk, path)`, keyed internally by `path_pk INTEGER PRIMARY KEY AUTOINCREMENT`. Holds `description`, `registration_method` (`manual`, `object_count` or `parent`), `refresh_generation`, `varve_home`, 5 inline `own_*` figure columns and 16 inline observation columns. [Path writer](../../internal/sqlite/paths.go) · [Own folders](../../internal/sqlite/own_folders.go) |
| `path_tags` | Direct inheriting tags keyed by `(path_pk, key)` in a `STRICT, WITHOUT ROWID` table, with secondary index `path_tags_key_value_idx(key, value, path_pk)`. [Tag writer](../../internal/sqlite/tags.go) |
| `path_attributes` | Unified zero-JSON direct attributes keyed by `(path_pk, key, value)` in a `STRICT, WITHOUT ROWID` table (`kind` in `'s'`, `'n'`, `'b'`, `'m'`, with `numeric_value REAL` for numbers). The `varve.inventory_id` attribute stores the raw inventory ID with `kind = 's'`. [Path writer](../../internal/sqlite/paths.go) · [Attribute rules](../../internal/storage/attributes.go) |
| `path_storage_class_totals`, `path_profiles`, `path_pattern_rules` | Stored figures of a Bucket's paths, all keyed by `path_pk` (`ON DELETE CASCADE`): own totals by storage class (`WITHOUT ROWID`), one compressed JSON subtree profile and pattern summary per path, and learned pattern rules that survive inventory swaps. [Stored totals](#stored-totals) |

The `paths` observation writers publish in [refresh_path.go](../../internal/sqlite/refresh_path.go), [first_observation.go](../../internal/sqlite/first_observation.go) and [inventory_version.go](../../internal/sqlite/inventory_version.go), and clear observations by removing rows in [paths_relink.go](../../internal/sqlite/paths_relink.go), [paths_unregister.go](../../internal/sqlite/paths_unregister.go) and [storage_remove.go](../../internal/sqlite/storage_remove.go).
The `varve.` tag writers are [own_folders.go](../../internal/sqlite/own_folders.go), [inventory_attempt.go](../../internal/sqlite/inventory_attempt.go), [inventory_use.go](../../internal/sqlite/inventory_use.go), [resources.go](../../internal/sqlite/resources.go) and [machines.go](../../internal/sqlite/machines.go).

Foreign keys are enabled. Deleting a storage cascades to paths, selected
listing locations and inventories. Deleting a path cascades by `path_pk` to its tags, attributes, own classes, profile and pattern rules. Only a `DELETE` does so: a trigger refuses to insert a registered path again, so `INSERT OR REPLACE` cannot delete it, and another refuses to change a registration's storage or path.

A machine referenced by a Filesystem or the singleton cannot be deleted, and
neither can an account that a Bucket belongs to. The composite foreign key on `inventory_selections(storage_pk, inventory_pk, manifest_sha256)` requires the selected inventory to belong to that storage and to have that manifest, which only a completed one has. It refuses deletion of the selected inventory (`ON DELETE NO ACTION`), and a new version of it changes the manifest in both rows (`ON UPDATE CASCADE`).

## Storages

The API has two kinds of storage and the record three. `storages.kind` is `machine_filesystem`, `remote_filesystem` or `bucket`, and the generated column `resource_kind` gives the API's `filesystem` or `bucket`. The CHECK constraints say which columns each kind has:

| Columns | `machine_filesystem` | `remote_filesystem` | `bucket` |
|---|---|---|---|
| `slug` | may be NULL | set | set |
| `filesystem_uri` | the place, as a `file:` URI | the address, never a `file:` URI | NULL |
| `machine_pk`, `marker_required` | set | NULL | NULL |
| `display_mount_uri`, `boot_volume_group`, `registered_volume_id_*` | may be set | NULL | NULL |
| `protocol`, `options` | NULL | set | set |
| `reader` | NULL | set, but NULL for `external` | set |
| `bucket_namespace`, `bucket_name`, `anonymous` | NULL | NULL | set |
| `cloud_account_pk`, `pricing_settings` | NULL | NULL | may be set |

- `protocol` is the public name of the protocol (`s3`, `azure_blob`, `hdfs`), and `external` for an import-only Filesystem, which nobody reads: it has no reader and no options. The column takes any name, so that a protocol added later needs no new schema.
- `display_mount_uri` is set only when the place is shown in another spelling than the one it is looked up by, as for a Windows share.
- `options` and `pricing_settings` are JSON objects. Varve keeps a name it does not know, reads the storage without it, and refuses to change that storage. Like the tags and attributes of machines, accounts and storages, they name no key twice and hold no null. [Settings](../../internal/storage/stored_settings.go)
- One partial unique index for each kind says what makes a storage the same one: machine and place, address, or protocol, namespace and name. A machine has at most one root: a boot volume group or `file:///`.
- Triggers keep a storage the one it is. Its ID, kind, protocol, Bucket identity and remote address never change, a slug or a required marker is never taken away, and an `INSERT OR REPLACE` that would delete another storage with its paths is refused. Machines and storages share one namespace of slugs and IDs.

The code, not the schema, checks what a provider allows: how a URI is normalized, which account fits which protocol, and the names and values of options.

## Physical layout and design choices

The v0.5 SQLite layout cuts redundant path text, avoids extra write amplification and keeps query plans index-driven.

- **Surrogate `path_pk` everywhere.** Every `path_*` child table references `paths(path_pk) ON DELETE CASCADE`, so `paths.path` lives in one table only. Narrow 8-byte integer keys shrink child tables and secondary indexes substantially compared to repeating `(storage_pk, path)` across five child tables.
- **`STRICT, WITHOUT ROWID` vs. rowid blob tables.** `path_tags`, `path_attributes` and `path_storage_class_totals` are `STRICT, WITHOUT ROWID` tables whose rows are small and always probed by leading `path_pk`, so clustering on their primary key eliminates a hidden rowid B-tree. `path_profiles` and `path_pattern_rules` stay standard rowid `STRICT` tables because their compressed JSON BLOBs often span overflow pages, and rowid tables keep primary B-tree interior pages compact.
- **Inline observations and `own_*` on `paths`.** Every observation publication already reads and checks `paths.refresh_generation`, and `own_*` shares the same 1:1 path lifecycle. Keeping the 16 observation columns and 5 `own_*` columns inline keeps each publish to one page write, avoids a foreign-key probe on every refresh and avoids `LEFT JOIN` null-coercion bugs across readers. `path_profiles` stays in a 1:1 side table because profiles are multi-kilobyte blobs rewritten wholesale during analysis and never read by `find`.
- **No circular foreign key for selection.** `inventory_selections` holds `inventory_pk` and references `inventories(storage_pk, inventory_pk, manifest_sha256)` directly instead of storing a second `inventory_id` back-pointer on `storages`. One table owns selection, and topological inserts need no deferred constraint workarounds.
- **Ancestor-first effective-tag plan.** Because `path_tags` clusters on `(path_pk, key)` rather than `(key, storage_pk, path)`, SQL effective-tag filters resolve candidate paths and their registered ancestors through `paths(storage_pk, path)` first and probe `path_tags(path_pk, key)` by primary key. Scoped reads load ancestor and descendant tags in bounded chunks.
  [Effective-tag queries](../../internal/sqlite/query_effective_tags.go)
- **The index of automatic registrations is partial.** `paths_automatic_idx` holds only the rows whose method is not `manual`, which each path list and each publication of totals reads. A query uses it only when it says `registration_method <> 'manual'` itself, not when it compares that with an argument.
- **No planner statistics.** Varve runs neither `ANALYZE` nor `PRAGMA optimize`. The conditions name their join order where it matters (`CROSS JOIN`), and in one measurement statistics alone made filters on common values about three times slower. Whoever adds them measures equality, range, set-member and facet queries first.
- **Free pages go back to the file system.** A record is created with `auto_vacuum = INCREMENTAL`, which SQLite accepts only before the first table. After a storage is removed or its totals replaced, Varve gives the free pages back when they are at least 1 MiB and a tenth of the record; until then later writes use them. Deleted text can stay in free pages.
  [Reclaiming space](../../internal/sqlite/reclaim.go)

## Unified zero-JSON attributes

Direct path attributes live in one zero-JSON table, `path_attributes(path_pk, key, kind, value, numeric_value)`, with `kind IN ('s', 'n', 'b', 'm')` for scalar string, canonical number, boolean and string-set member. Every kind stores canonical UTF-8 text in `value`, and `numeric_value` holds the IEEE-754 `REAL` value if and only if `kind = 'n'`.

Two indexes and a trigger beside the primary key serve writes and queries without a separate terms table or JSON parsing in SQL:

- `PRIMARY KEY (path_pk, key, value)` clusters all rows of a path together and deduplicates set members.
- The trigger `path_attributes_one_value` refuses a second row of a key unless both are set members. It reads the rows of the key by the primary key, where an index would copy them.
- `path_attributes_key_value_idx` on `(key, value, kind)` serves equality, prefix globs, `--facet` counts and `varve.inventory_id` lookups.
- `path_attributes_key_numeric_idx` on `(key, numeric_value) WHERE kind = 'n'` serves numeric equality and ranges. A query uses it only when it says `kind = 'n'` itself.

Five invariants keep writes, reads and queries consistent across SQLite and Go:

1. **Single normalized numeric representation.** Every numeric attribute passes through `internal/storage/attributes.go`, rejecting non-finite numbers and integer-valued numbers outside `±(2^53−1)` and normalizing `-0` to `0`, `1.50` to `1.5` and `1e2` to `100`. Both `value` and `numeric_value` come from that normalized value. Queries compile quoted literals against `kind IN ('s', 'm')`, unquoted numeric literals against both the text branch and `kind = 'n' AND numeric_value = ?`, numeric ranges against `numeric_value`, and prefix globs (`@k:geo*`) into bytewise `>= lower AND < successor(lower)` bounds over `COLLATE BINARY`.
   [Condition compiler](../../internal/sqlite/query_condition.go) · [Prefix bounds](../../internal/pathcond/prefix.go)
2. **Serialized replacement writes for scalar/set exclusion.** A trigger refuses a scalar (`'s'`, `'n'`, `'b'`) beside any other row of the same `(path_pk, key)`. Every mutation goes through one write helper in a write transaction. The helper validates the whole resulting map against the 64 KiB canonical JSON budget, refuses promoting `""` or non-strings to a set, deletes all existing rows for each changed key, and inserts the replacement rows. It never issues a value-keyed upsert that could leave a prior scalar value behind.
   [Attribute writer](../../internal/sqlite/paths.go) · [Mutation rules](../../internal/storage/attributes.go)
3. **Reserved `varve.*` keys and promotion trigger.** `varve.inventory_id` is stored as `kind = 's'` with the raw ID string (no JSON quotes) and queried through `path_attributes_key_value_idx`. Because every mutation uses delete-then-insert, `AFTER INSERT ON path_attributes` when `NEW.key NOT GLOB 'varve.*'` promotes automatic paths to `manual` on any user attribute write, including an empty string scalar. Clearing all attributes preserves `varve.*` rows.
4. **Negation, typed facets, key counts, search and sorting.** Negation (`-@k:v`) compiles to path-level `NOT EXISTS` so paths missing the key match. `--facet @key` groups by `CASE WHEN kind = 'm' THEN 's' ELSE kind END, value` so scalar strings and set members share string buckets while numbers and booleans stay distinct; because `(path_pk, key, value)` is unique and scalars and sets cannot coexist on one key, `count(*)` equals distinct matching paths. `CountAttributeKeys` counts distinct `path_pk` rows per key, and `--sort @key` orders string sets by `min(value)` even on descending sorts.
   [Attribute facets and key counts](../../internal/sqlite/query_attributes.go) · [Facet sorting](../../internal/storage/facets.go)
5. **Pragmatic string limits.** `paths.path` remains uncapped so valid long Linux paths and multibyte cloud keys never fail registration. `CHECK` constraints cap keys at 128 UTF-8 bytes, set members at 1,024, scalar strings and tag values at 2,048, descriptions at 4,096 and storage class names at 256. They refuse a NUL byte in these and in a path, so a text search never stops short in a value, and in a description and a tag value every control character but a tab and a line break. Go checks the same on write, and the 4 KiB per-value and 64 KiB per-map canonical JSON budgets.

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

Every stored profile is of the inventory in use. The
handle's `profiles_manifest_sha256`, not the profile's row, names the
manifest whose keys every stored profile of the storage holds: a reader
serves a profile, complete or not, only while that column equals the
handle's `manifest_sha256`. Every writer
stores a profile at the handle's manifest. A new version carries the
profiles it leaves by moving that column with the handle's
`manifest_sha256`, one row in the transaction that publishes the version,
whatever the number of profiles, and only from the version it replaces:
otherwise it deletes them. Every other change of the inventory in use or
of its version deletes them and sets the column to null, and only a
build, which replaces them all, sets it otherwise. Billable bytes, in `path_storage_class_totals` and in a
profile's classes, hold at the class's minimum size beside them: price them only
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
is the format: `0x00` for raw UTF-8 JSON, `0x01` for one zstd frame. Varve compresses a value unless it is under 128 bytes or
compression does not shrink it. A `CHECK` constraint lets SQLite refuse
a value of another format, while Go checks that the uncompressed payload is one JSON object. A read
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
[folderBudget](../../internal/usage/folders.go) ·
[Usage from stored totals](../../internal/explore/stored_usage.go) ·
[Answer](../../internal/usage/stored.go) ·
[Reader](../../internal/sqlite/stored_figures.go)

## Identities that must survive a rewrite

The integer primary keys stay inside the database. Public IDs store a 12-byte payload.

Its first four bytes encode Unix seconds and the remaining eight come from the random
source. The type comes from the table or storage kind.
[ID encoding](../../internal/extid/extid.go)

A re-registration must get a fresh `path_pk` even when its path and timestamp
match the old row. It is the internal key that batch receipts and observation
claims compare. A cursor whose page ends at a path longer than 1024 bytes carries
the key and the path's digest in place of the path, encrypted under a key derived
from the server's cursor key, so that it can be sent back. Preserve the `sqlite_sequence` high-water mark (`MAX(old_seq, max_path_pk)`) if you copy or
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

- The domain tables are `STRICT`. Counts and byte figures are nonnegative, and a recorded Filesystem total capacity must be positive. An inventory's three capacity figures and their timestamp are present together.
- A path with an observation sets `observed_kind`, `observation_coverage`, `observation_source`, `observed_at` and `current_through_at`. Entry and subtree fields depend on `observed_kind`. Disk entry allocation belongs to files and subtree allocation to directories. Live files and directories require length. A directory or prefix requires a file count. An object that is also a prefix has both entry and subtree facts.
- A path with no observation leaves all 16 observation columns `NULL`. An absent path has `full` coverage and no sizes. Non-default exclusion counts, missing-measurement counts and `from_report` provenance live in nullable JSON `observation_details`, which is `NULL` when every field is zero or false. A CHECK takes only the members that the code knows, each count an integer not below 0, because a read refuses any other and with it the whole answer; a later fact is a column of its own; a positive `unread_entries_only_count` requires `truncated` coverage, and omitting it means the sole truncation cause was not established rather than zero. [Observation details](../../internal/storage/observation_details.go) · [Current through](../../internal/storage/time_compare.go)
- Provenance keeps asymmetric lineage nullability: inventory observations require `observation_version_stamp_sha256` and allow `observation_inventory_id` to be `NULL`, while live observations carry both (when written into an inventory version) or neither. Neither provenance column has a foreign key, so deleting the source inventory leaves the observation intelligible. Readers translate an observation stamp matching `inventory_selections.observation_lineage_sha256` to the handle's current `manifest_sha256`. [Provenance tests](../../internal/sqlite/path_provenance_test.go)
- `path_tags` requires nonempty keys and values. `path_attributes` enforces valid `kind`, `(kind = 'n') = (numeric_value IS NOT NULL)`, a finite `numeric_value`, boolean `'true'`/`'false'` text, nonempty set members and one scalar or one set per key. A registration keeps its `path_pk`, storage and path: a trigger refuses their change. Container `storages.attributes`, machine tags and cloud-account tags are JSON objects. [Attribute validation](../../internal/storage/attributes.go)
- An inventory has a result, with its coverage, file count, start, end and manifest digest, exactly when it is completed. Only an interrupted one has an interruption reason, a listing error is a failed one's, and the times of its attempt, its cancel request and its end are those its status has. A managed inventory, one Varve lists, has an attempt with a number and an auth mode in every status. An external or received one, which a client commits, has neither, and may be in any status, so a commit can be recorded before it is settled. An external one requires a location in every status; a received one has none, its files being in its folder of the home. `imported_from` and `report_format` belong to `origin = 'imported'` alone, and a report states one instant (`observed_from IS observed_at`). Only external and received inventories can match by name alone, and only an external inventory has a snapshot. `created_at` is when the listing was requested or, of a committed one, recorded. Internal phases refine only active statuses.
- `INSERT OR REPLACE` and `UPDATE OR REPLACE` delete the row in their way with everything that hangs on it, and fire no delete trigger. A trigger refuses them for machines, the record's machine, cloud accounts, storages, inventories and registered paths, and refuses another key for such a row by any of its names (`rowid`, `_rowid_`, `oid` and the column's own): `UPDATE OF` one name does not fire for the others. The other tables have none: a row there is the value of its key, and nothing hangs on it. Such a trigger fires before `ON CONFLICT` too, so no statement writes those tables with one. An inventory keeps its ID, storage and origin, and a storage keeps its root registered and takes only the kinds of path that it has. [Schema rule tests](../../internal/sqlite/schema_rules_test.go) · [Every way to replace a row](../../internal/sqlite/schema_replace_test.go)
- Unique indexes protect storage slugs, machine mount points, the boot volume group per machine, Bucket identity and provider account identity. Only one inventory per storage may be active. An inventory with a location is unique by storage, location and manifest, and a received inventory by storage and `commit_key`, the SHA-256 of its handle ([Repeats](inventories.md#repeats)).
- A Filesystem of another machine keeps its path as a `file:` locator in that machine's form, by how the path begins and not by the server's system: `file:///D:/data` for `D:\data`, `file://nas/lab/data` for `\\NAS\Lab\data`, and `file:///C%3A/x` for a POSIX `/C:/x`. `filesystem_uri` folds the case of a share's server and share and identifies the disk; `display_mount_uri` keeps the case given first, which is answered, when it differs. A CHECK takes one spelling of each address: no empty, `.` or `..` name, no escaped `.` or `/`, and a `/` at the end of a root alone, so that `file:////` is no second root. [machine_path.go](../../internal/storagepath/machine_path.go) · [Path rules](../../api/v1/spec/api/addStorage.md#the-path-on-another-machine)

## Opening and changing the schema

Varve 0.5.0 starts the schema at one baseline migration, `00001_schema.sql`, which replaced the twelve migrations before it. It stamps the file header with `PRAGMA application_id = 0x56525631` and `PRAGMA user_version = 3`. Goose records applied migrations in `goose_db_version`, starting at version `1` for this baseline. `user_version` names the baseline that the migrations start from: development builds wrote 1 and 2 before the format was final, and a numbered migration leaves it alone.

A release freezes the baseline. After it, every schema change is a new numbered migration, and `00001_schema.sql` never changes: two records of the same version numbers must have the same schema. Two checks hold this. `TestBaselineNeverChanges` holds the SHA-256 of the file. An open compares the record's *schema fingerprint* with the one `schemaFingerprints` gives for its version: the SHA-256 of the `CREATE` statements in `sqlite_schema`, without comments and with white space folded, leaving out the tables of Goose and SQLite. It does not cover a `PRAGMA`: a record whose `auto_vacuum` something else changed opens, and only keeps its free pages. A record with a column, index, trigger or table more, less or other than its version has is refused before a query fails on it. A migration adds its version's fingerprint to that map.

Before invoking Goose, `validateSchemaVersion` inspects `application_id`, `user_version`, `goose_db_version` and the fingerprint in one read transaction. It refuses a foreign application ID, a newer `user_version`, an earlier one, a newer Goose version, or another fingerprint, and leaves the file as it is. It also refuses a record from before the baseline (`application_id = 0x56525631`, `user_version = 0`, Goose versions 1..12), and names the guide [Upgrade a record](../guide/upgrade-a-record.md).

That guide converts a record of versions 6..12, which the 0.4 release candidates and later development builds wrote, with [`scripts/migrate-v04-to-v05.py`](../../scripts/migrate-v04-to-v05.py). Nothing converts versions 1..5, of 0.3.0 and earlier. The script refuses a record that another process has open, which it tells by the lock of an open connection on the `-shm` file. It opens the record read-only and checks every string limit, and the rules of descriptions, tags and the names of credentials, before it creates an output file. It creates the destination directly from `00001_schema.sql` with `goose_db_version = 1`, and copies all tables in one transaction. The checks, the unique indexes and the triggers that refuse are there before the rows, so a row this schema refuses is named with its table and rule, also one with a time or digest that is none, and no file is left; the triggers that write come after, so `registration_generation` and automatic rows stay unchanged. It preserves the `paths` `sqlite_sequence` high-water mark, and runs `PRAGMA foreign_key_check` and `PRAGMA integrity_check`. Release archives do not hold it: it needs the schema of its own source tree, so the guide downloads the source of the release. [Conversion tests](../../internal/sqlite/convert_record_test.go)

From the baseline onward, an open that is not read-only applies newer numbered migrations under the migration lock, and the command reports the upgrade. A migration marked `NO TRANSACTION` commits its changes in one transaction of its own, and Goose writes the version row after that commit. A crash between the two would leave the new schema at the old version, which an open refuses, so such a migration writes its version itself ([Change a constraint or a table](#change-a-constraint-or-a-table)). Stop any server of an earlier release before opening a record with a newer release.

Every time is an `INTEGER`, the microseconds since the Unix epoch in UTC, and every SHA-256 a `BLOB` of its 32 bytes; CHECKs refuse other types, a time outside the years 1 to 9999 and another length. Every instant reaches the adapter cut to the microsecond ([storage.Instant](../../internal/storage/instant.go)), and only the adapter converts these values. In a SQL shell, `datetime(observed_at / 1000000, 'unixepoch')` shows a time and `lower(hex(manifest_sha256))` a digest.
[Schema checks](../../internal/sqlite/open_schema.go) ·
[Encodings](../../internal/sqlite/stored_values.go) ·
[Open refusal tests](../../internal/sqlite/open_existing_refusal_test.go) ·
[Baseline upgrade refusal tests](../../internal/sqlite/open_upgrade_test.go)

[Schema identity tests](../../internal/sqlite/schema_identity_test.go)

For a future schema change, add a numbered migration in [internal/sqlite/migrations/](../../internal/sqlite/migrations/), add its fingerprint, edit the [SQL queries](../../internal/sqlite/queries/) and run `make generate`. Any schema change must preserve every foreign key.

sqlc reads `schema.gen.sql`, the schema that the migrations leave, and not the migrations, as it cannot read every statement they may use. [schemagen](../../internal/sqlite/schemagen/main.go) writes that file, and it is an input of sqlc alone.

### Change a constraint or a table

Every `CHECK` has a name, `<table>_<what>`, because SQLite drops one by its name alone. `ALTER TABLE ... DROP CONSTRAINT` and `ADD CONSTRAINT ... CHECK (...)` change one in place, and adding one reads every row. `DROP NOT NULL`, a new nullable column and a new unique index need no rebuild either. A `UNIQUE` or a foreign key inside the table does, which is why an identity that may change is a unique index.

A rebuild that makes the new table, copies the rows, drops the old one and renames the new one **deletes every child row** when foreign keys are on: `DROP TABLE` deletes the rows first, and they cascade. Goose runs a migration in a transaction, where `PRAGMA foreign_keys = OFF` does nothing. Write the rebuild of a table that others refer to in this order, each statement between `-- +goose StatementBegin` and `-- +goose StatementEnd`:

1. Begin the file with `-- +goose NO TRANSACTION`, then `PRAGMA foreign_keys = OFF` and `BEGIN IMMEDIATE`.
2. Drop every trigger that names the table, those on other tables too. The rename fails otherwise.
3. Create `<table>_new` with the new definition, and copy the rows with `INSERT OR ROLLBACK`, every column named but the generated ones, and the primary key kept.
4. For a table with `AUTOINCREMENT`, give `<table>_new` the row that the table has in `sqlite_sequence`, so that no key is used twice.
5. Drop the table, rename `<table>_new`, and create its indexes and all the triggers again.
6. Insert `(SELECT count(*) FROM pragma_foreign_key_check)` with `INSERT OR ROLLBACK` into a temporary table whose one column has `CHECK (found = 0)`, so that a broken reference undoes the migration, and drop that table.
7. Insert the migration's own version into `goose_db_version`, so that a crash before Goose writes its row leaves the new schema at its own version. Create a `TEMP` trigger on that table that ignores a version it holds, so that Goose does not write a second row. Then `COMMIT` and `PRAGMA foreign_keys = ON`.

A migration that fails leaves `foreign_keys` off on its connection, which the open closes.

`TestRebuildKeepsChildren` rebuilds each table that others refer to so, and `TestRebuildThatFailsChangesNothing` has a broken reference and a refused row. [Rebuild tests](../../internal/sqlite/schema_rebuild_test.go)
