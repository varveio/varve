# The stability promise

[Stability](README.md#stability) defines the promise within a minor version and when a new minor version may change a stable part.

## What does not change

Within a minor version the promise covers these stable parts:

- A route and its method.
- An `operationId`.
- The name, type and meaning of a parameter and of a member.
- Which members a request must give.
- The guarantee that a response member which is never null stays so.
- What an enumeration value means.
- A failure's `code`, its HTTP status and the `details` listed for it.
- Each rule under [Rules that hold everywhere](README.md#rules-that-hold-everywhere).

## What may be added

In any release, without notice, the API may add:

- An operation.
- A parameter or member of a request that is optional and whose absence means what the request meant before.
- A member of a response. A client ignores a member it does not know.
- A value of an enumeration that a response carries: a kind, a provider, a source, a status, a reason, an outcome, an `ErrorCode`, a warning's code, a feature of `Server.features`.
- A key in a failure's `details`.

For a response enumeration, a client accepts a value it does not know. It shows it or passes it on as the word it is, and never takes it for a value it knows.
The `enum` lists in the HTTP contract give the values of this release, not a closed set.

## What is no part of the promise

The promise excludes the words of a `message`, the order of an object's members and what a cursor holds.
It excludes a line that begins `x-go-`, which is for this repository's own generator, and everything marked experimental.

## Left out, null or empty

Where a member of a response may be left out, these meanings apply everywhere and in every release.

| Response member that may be left out | Meaning |
|---|---|
| Left out | The member does not apply here, as a price does not apply to a Filesystem, or the request did not ask for it. |
| Null | It applies and its value is unknown or there is none. |
| Empty (`[]`, `{}`) | It applies and holds nothing. |

A client never reads a member left out as null or as empty.

## Experimental

An operation, schema, member or parameter marked `x-experimental: true` may change or leave in any release, a patch release included.
No release notes have to list it. Its description says `Experimental`.

An experimental member of a schema that is not experimental is never in its `required`, so that it may leave.
This release still writes that member in every answer, except where the contract says it is not built yet or is left out.

What exists only for an experimental part is experimental with it, including an error or reason that it alone answers.
Only experimental parts answer the estimated cost (`EstimatedStorageCost`, `StoragePricing`), so it too is experimental.
The parts that answer the cost are the usage, grouped totals, the cost members of a page of entries, and the member `pricing` of a storage.

A request that uses no experimental part is stable, whatever else the operation takes.
The command line marks the flags that reach these parts in the same way ([*Stability*](../cli/stability.md)).

The mark is independent of whether a part is built. A description that says `not built yet` loses those words when the part is built and keeps `Experimental`.

## Experimental parts in this release

This release marks these parts experimental:

- The usage (`getUsage`).
- `boot_volume_group`.
- Registering a file of paths (`applyPathBatch`).
- Grouped totals (`group_by` and what it answers, `PathGroup`).
- Imported folder and prefix listings (`Inventory.scope_prefix`).
- Reading a named inventory (`RefreshRequest.inventory_id`).
- File patterns for a path (`getFilePatterns` and what it answers, `FilePatternSummary`).

Each part in the right column is experimental in this release. The left column identifies the corresponding stable or already experimental part.

| Stable, or experimental already | Experimental beside it |
|---|---|
| the usage, experimental whole | its parts and the usage of a machine (`getMachineUsage`), their parameters `include`, `tag`, `size_band`, `extension`, `modified_at_gte`, `modified_at_lt` and `resolution`, and every schema they alone answer (`UsagePart`, `UsageParts` and the schemas of its members, `UsageAddress`, `MeasuredSpace`, `MachineUsage`, `FilesystemInventory`, `UncountedFilesystems`); in the usage report itself `direct.estimated_storage_cost`, and `raw_key`, `display_name` and `issue` of a child |
| `getRecord` without `view` | the status view: `view` and its parameters `location`, `include`, `under` and `tag`, `Record.status`, and the schemas the view alone takes or answers (`RecordView`, `RecordStatus`, `RecordLocation`, `RecordScope`); the build members of `Server` (`name`, `version`, `commit`, `built_at`, `api_version`) |
| `listPaths` in path order | `sort` and `direction` |
| `PathSort` by a built-in word | `PathSort` by a tag `KEY` or an attribute `@KEY`; `PathListSort`, the order `listPaths` takes, whose values `kind` and `tags` `PathSort` does not have |
| `EntrySort`: `name`, `kind`, `size_bytes`, `file_count`, `last_modified_at`, `allocated_bytes`, `shown_bytes` | its values `registered_at`, `issue` and `tags` |
| `listEntries` | `Entry.estimated_storage_cost`, `Entry.effective_tags`, `EntryPage.pricing`, and `reason` in the details of its `INVALID_PATH` |
| `listTagValues` under the basis `set` | `basis`, and its value `effective` |
| `queryPaths` | `under_path` without `storage_ids`, `group_unfiltered_keys`, and `storage_slug` of an item |
| `refreshPath` | `RefreshRequest.source` |
| `listInventories` with one `status` | `status` given more than once |
| an inventory | `stage`, `supervised`, `resume_reason`, `interruption_reason`, `stored_bytes`, `progress.phase`, `progress.retained_entry_count` and `result.artifact_state` |
| a storage | `inventory_use` (`InventoryUse`) and `pricing` (`StoragePricing`); `lookup_location` in the request that adds a Bucket, `location_lookup_skipped` in its answer, and `mount_check_skipped` in the details of the `NOT_IMPLEMENTED` that refuses a Filesystem whose mount cannot be looked up |
