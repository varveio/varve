# The record and the inventory

The record holds storages, the concrete paths people register, what they write about them, their latest observations and analyzed figures. An inventory holds the entries from a listing. A read joins those entries to the registrations that describe them.

## The parts

| Part | What it is | Kept in |
|---|---|---|
| Storage | A Filesystem or a Bucket that was added, with optional container `attributes` | The record |
| Inventory | A dated listing or store report of a storage or an imported scope. A storage may select one | Files at the inventory's location; the record holds its metadata and ID |
| Registered path | One concrete path in one storage that someone chose to record, or that an analysis registered automatically | The record |
| Description, tags, attributes | What a person, a script or an agent wrote on a registered path | The record |
| Observation | The latest published measurement of a registered path, or nothing yet | The record |
| Stored figures | Analyzed own totals, storage-class breakdowns, subtree profiles and learned pattern rules for a Bucket | The record |

A registered path has no public ID of its own. Its storage and its path identify it, so the same path string on two machines is two registered paths.

Varve v0.5 keeps `paths` strictly concrete: every row names one exact path or key prefix inside one storage. Pattern-backed or cross-path logical units stay outside Varve core.

The [glossary](../glossary.md) has one line for each term, and the [OpenAPI schemas](../../api/v1/openapi/components/schemas/) define them.

## Storage attributes and root paths

A storage row holds its own container-level `attributes` map on `storages`. Container attributes describe the storage itself, such as its role or publisher, and never inherit to paths.

Container attributes stay separate from the root `""` path's tags and attributes. Running `varve storage edit --tag` continues to write inheriting tags on the root `""` path so they apply across the storage.

## Why the record is sparse

A storage can hold billions of files, and nobody can say something useful about each one. People can say something about a folder: whose it is and what it is for. The record has no entry for each file; it has an entry for each path someone registered, at any depth.

A registered path is usually a folder, or a key prefix in a Bucket. It can also be one file or one object: nothing stops you from registering, describing and tagging a single file. Describing the folders higher up is usually enough to start with, because tags written there reach everything below.

A folder that nobody registered still has a size, which `varve du` shows from an inventory or a permitted live disk read. For each tag key, its files take the closest setting on a containing registered path.

## One model for files and objects

A Filesystem has folders and files. A Bucket has keys, and a key prefix that ends in `/` plays the part of a folder. Varve treats both as a path inside one storage.

The same commands register, describe, tag and measure a folder on a disk and a key prefix in a Bucket. The two differ in what a listing can tell: a Filesystem reports disk allocation and hard links, while a Bucket reports a storage class for monthly cost estimates.
[How Varve counts hard links](hard-links.md) and [Pricing a Bucket measurement](cost-estimates.md) cover each.

## Written and measured

Each registered path holds two kinds of statement, and they never mix.

- **Written.** A description, tags and attributes. They stay until someone changes them, and a refresh never changes them.
- **Measured.** The observation: what exists there, how many files and bytes, when it was read and from which source. Publication replaces it when a read meets the [settlement rules](refresh-publication.md), and an edit never changes it.

So a path can be registered before anything exists there, and what was written stays when the files are gone.

Each observation records 16 inline fields on the registered path:

- **State:** `observed_kind` and `observation_coverage` (`full` or `truncated`).
- **Entry:** `entry_size_bytes`, `entry_allocated_bytes` and `entry_last_modified_at`.
- **Subtree:** `subtree_file_count`, `subtree_size_bytes`, `subtree_allocated_bytes` and `subtree_last_modified_at`.
- **Freshness:** `observed_from`, `observed_at` and `current_through_at`. Persisting `current_through_at` at publication time fixes the freshness cutoff for store reports instead of recomputing a hardcoded lag on every read.
- **Provenance:** `observation_source` (`live` or `inventory`), `observation_inventory_id` and `observation_version_stamp_sha256`.
- **Details:** `observation_details`, a sparse JSON object omitted (`NULL`) when all counters are zero and the observation is not from a store report. It holds only non-default exclusion counts, missing-measurement counts and `from_report` provenance.

## Tags and attributes

Tags and attributes serve different queries and never merge.

- **Tags (`tags`).** One string per key, **inherited** from the nearest registered ancestor that sets the key. Grouping (`--group-by`) reads tags only, so each file or path lands in one disjoint bucket under that key.
- **Attributes (`attributes`).** Direct facts on one path, **never inherited**. Each key stores its value as written: a scalar `string`, finite IEEE-754 `number`, `boolean`, or a sorted, deduplicated non-empty `string[]` set.

Because a path can belong to several values of a `string[]` attribute at once, `--group-by` does not accept attributes. Instead, `--facet @key` counts distinct matching paths per typed value bucket, where set members overlap across buckets and scalar strings share string buckets with set members while numbers and booleans stay separate.

When an inventory is in use, a table grouped by one tag key counts each file once: under the value of the nearest registered path above it that sets the key, or in the row with no value when none does. A registered path in between that sets only other keys does not change this.
[Ownership of grouped figures](grouped-figures.md) gives the rules and the exceptions.

## Stored figures

Analyzing a Bucket's inventory in use (`varve inventory analyze`) persists four kinds of figures in the record:

- **Own totals (`own_*`).** Direct file count, byte size, unsized count and newest modification time for objects not claimed by a deeper registered path, stored inline on `paths`.
- **Own classes (`path_storage_class_totals`).** The same own totals split by storage class, with billable bytes and minimum-size counts at the price list's minimums.
- **Profiles (`path_profiles`).** One compressed subtree profile and layout-pattern summary per registered path, valid while the inventory in use matches the handle's `profiles_manifest_sha256`.
- **Pattern rules (`path_pattern_rules`).** Learned pattern rules kept per path across inventory swaps so later analyses recount patterns without resampling.

Filesystems do not keep stored figures because hard links can make a file belong to another branch.
[Stored totals](record.md#stored-totals) documents the storage layout and validity checks.

## What Varve does not keep

Varve keeps no file contents. An inventory holds what a listing reports for each entry, such as its name, size and modification time. Varve does not move, copy or delete what is in storage.

## Where to read next

- [SQLite record invariants](record.md)
- [Managed inventory attempts](inventories.md) and [inventory selection](inventory-selection.md)
- [Resolving a target](targets.md)
- [How a refresh is published](refresh-publication.md)
