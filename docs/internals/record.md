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
| `machines`, `record_machine` | An integer key joins a machine to its Filesystems. The singleton selects the record's own machine. Its first Filesystem or a machine edit can create that machine. [Machine writer](../../internal/sqlite/machines.go) |
| `storage_resources` | One Filesystem or Bucket, with optional selected inventory. A Filesystem has a machine and declared and current locators. A Bucket needs a slug and has no mount, marker or volume identity. Adding either storage registers its root. [Filesystem creation](../../internal/sqlite/filesystem_add.go) · [Bucket creation](../../internal/sqlite/bucket_create.go) |
| `cloud_accounts`, `bucket_bindings` | Accounts have separate slugs. A binding relates one storage to its provider, namespace, Bucket name and optional account. Provider settings are JSON. [Account writer](../../internal/sqlite/cloud_accounts.go) |
| `paths` | One registration per `(storage_pk, path)`, including the empty root. Varve's own folder registrations use the same table. `varve_home` identifies a home row created by Varve. [Path writer](../../internal/sqlite/paths.go) · [Own folders](../../internal/sqlite/own_folders.go) |
| `path_tags`, `path_attributes` | Direct metadata uses the composite path key plus metadata key. Attribute values are scalar JSON text. The `varve.inventory_id` attribute identifies the managed inventory folder. [Tag writer](../../internal/sqlite/tags.go) |
| `inventories`, `inventory_handles` | The row records ownership, attempt, progress and result. The selected handle stores location, manifest digest and listing metadata. Change it together with the storage's selected inventory ID. [Selection](inventory-selection.md) |

The `paths` observation writers publish in [refresh_path.go](../../internal/sqlite/refresh_path.go), [first_observation.go](../../internal/sqlite/first_observation.go) and [inventory_version.go](../../internal/sqlite/inventory_version.go), and clear observations by removing rows in [paths_relink.go](../../internal/sqlite/paths_relink.go), [paths_unregister.go](../../internal/sqlite/paths_unregister.go) and [storage_remove.go](../../internal/sqlite/storage_remove.go).
The `varve.` tag writers are [own_folders.go](../../internal/sqlite/own_folders.go), [inventory_attempt.go](../../internal/sqlite/inventory_attempt.go), [inventory_use.go](../../internal/sqlite/inventory_use.go), [resources.go](../../internal/sqlite/resources.go) and [machines.go](../../internal/sqlite/machines.go).

Foreign keys are enabled. Deleting a storage cascades to bindings, paths, selected
listing locations and inventories. Deleting a path cascades to its direct metadata.

A machine referenced by a Filesystem or the singleton cannot be deleted. A bound
account cannot be deleted. The selected inventory has a composite foreign key that also
requires it to belong to that storage.
Deleting the selected inventory is refused by that key.

## Identities that must survive a rewrite

The integer primary keys stay inside the database. Public IDs store a 12-byte payload.

Its first four bytes encode Unix seconds and the remaining eight come from the random
source. The type comes from the table or storage kind.
[ID encoding](../../internal/extid/extid.go)

A re-registration must get a fresh `registration_pk` even when its path and timestamp
match the old row. Preserve the `sqlite_sequence` high-water mark if you copy or
rebuild `paths`. Otherwise an outstanding observation claim could write into a
replacement registration.
[TestFirstObservationRejectsReplacementWithSameRegistrationTime](../../internal/sqlite/first_observation_test.go)

Machine names and storage slugs share one namespace for target resolution. Insert and
update triggers also prevent reuse of a machine ID payload by a storage or vice versa.
Filesystems may lack a slug.

Slug spelling and reserved names are checked in Go. Renaming a storage or machine
updates Varve's corresponding folder tags in the same transaction.
[Slug checks](../../internal/storage/service.go) ·
[Storage updates](../../internal/sqlite/resources.go) ·
[Machine renames](../../internal/sqlite/machines.go)

## Constraints across fields

- The ten domain tables are `STRICT`. A lossless conversion is allowed. Counts and byte figures are nonnegative, and a recorded Filesystem total capacity must be positive. The handle's three capacity figures and their timestamp are present together.
- A path with an observation has a kind, source, time, coverage and five exclusion counts. Entry and subtree fields depend on the kind. Disk entry allocation belongs to files and subtree allocation to directories. Live files and directories require length. A directory or prefix requires a count. An object that is also a prefix has both entry and subtree facts.
- A path with no observation has no figures. An absent path has full coverage and no sizes. Preserve the omission counts beside a known sum. A positive `unread_entries_only` requires truncated coverage.
- Inventory observations record the inventory ID and run digest. A live observation written into an inventory version uses a separate ID and digest pair. Neither provenance ID has a foreign key, so deleting the source inventory leaves the observation intelligible. [Provenance tests](../../internal/sqlite/schema_amend_test.go)
- Tags require a nonempty key and value. Attributes require a nonempty key and a JSON string, number or boolean. Application-level size and number checks still apply. Machine and cloud-account tags are JSON objects. [Attribute validation](../../internal/storage/attributes.go)
- An inventory result's coverage, end and manifest digest are present together. An external inventory requires an import time, location and digest. Only an external inventory can match by name alone. A managed inventory has an empty snapshot. A non-imported attempt requires a request time, attempt number and auth mode. Internal phases refine only active statuses.
- Unique indexes protect storage slugs, machine mount points, the boot volume group per machine, Bucket identity and provider account identity. Only one inventory per storage may be active. An inventory with a location is unique by storage, location and manifest.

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

A server of an earlier release still running on the record fails once the record
is upgraded, so stop it before the first open of the new release.

Use the adapter's fixed UTC text format so timestamp comparisons retain subsecond
order. [Schema checks](../../internal/sqlite/open_schema.go) ·
[Timestamp writer](../../internal/sqlite/repository.go) ·
[Open refusal tests](../../internal/sqlite/open_existing_refusal_test.go)

For a schema change, add a numbered migration. Edit the
[SQL queries](../../internal/sqlite/queries/) and regenerate sqlc output when the
inputs change.

The adapter enforces that a selected inventory is completed and that the handle agrees
with it. A schema change must preserve that transaction as well as the foreign keys.
