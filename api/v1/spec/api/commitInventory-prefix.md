# A listing of one prefix, imported

An imported listing (`location`, or a handle reserved with `origin: imported`) may cover a single Filesystem folder or a single Bucket key prefix.
Varve records that folder or key prefix in `scope_prefix` (null for whole-storage listings) and never treats the listing as covering the whole storage.
See [`commitInventory`](commitInventory.md#its-use) for activation rules.

## Interpret the keys of a Filesystem folder

Swath writes a folder listing in one of two ways:

| Filesystem listing | Keys | Path in the Filesystem |
|---|---|---|
| Root at a folder under the Filesystem's `path` (`/mnt/work/lab`), no prefix | Relative to that folder (`sub/a`) | `scope_prefix` is the folder (`lab`); `sub/a` denotes `lab/sub/a`. |
| Root at the Filesystem's `path` (`/mnt/work`), prefix naming the folder (`lab/`) | Relative to the Filesystem root (`lab/sub/a`) | `scope_prefix` is `lab`; keys stand as written. |

A listing with both a root under `path` and a prefix is refused (`scoped`).
Varve never rewrites the files; every later read interprets keys from the manifest and verifies agreement with `scope_prefix`.

In the first form, the folder itself has no entry, so its own directory space is counted as one unmeasured entry (`unmeasured_entries`) in the receipt, in the folder's `subtree`, and when returned as an entry; `allocated_bytes` is the sum of recorded entry disk usage (null if none is recorded).

## Place the Filesystem folder

Varve checks every component from the Filesystem root to the folder: each must be a directory on the Filesystem's device reached without following symbolic links.
`scope_prefix` uses the spelling returned by the disk and is never the root.
Placement fails for a missing, uninspectable, non-directory, cross-device, or symlinked component, or for an unreachable Filesystem or one on another machine.

- If placement fails when the listing root is under `path`, the commit fails with `other_storage`.
- If placement fails when the listing root is `path` itself with a prefix, the commit fails with `scoped`.

When the listing root is a folder under `path`, its entries must record the placed folder's device (an empty folder listing records no device and fails with `other_storage`).
In both forms, a folder listing must stay on one filesystem and contain no entries from another device; otherwise it is refused with `scoped` (with `cause: not_one_filesystem` when only the single-filesystem filter is missing).

## Identify a Bucket prefix

Bucket identity is checked as for a whole Bucket ([*Match the storage*](commitInventory.md#match-the-storage)).
The key prefix must be non-empty and end in `/` (e.g., `lab/`), and is stored verbatim in `scope_prefix`.
A prefix missing its trailing `/`, an empty prefix on a scoped listing, or a prefix contradicting the listing's source address is refused with `scoped`.

## What is read while it is in use

While an imported single-prefix listing is in use, every `source: inventory` operation reads only that listing.

### List entries or read usage at or under the prefix

`listEntries` and `getUsage` answer from the listing with its own `coverage`, `unread_entries_only`, and warnings.

### List entries above the prefix

For the root or any ancestor of `scope_prefix`, `listEntries` returns only the single child folder or key prefix leading toward `scope_prefix` (with `subtree` populated only when that child is `scope_prefix` itself, otherwise null), `total: null`, `next_cursor: null`, and `listing.coverage: truncated` without `unread_entries_only`.

### Read usage above the prefix

For the root or any ancestor of `scope_prefix`, `getUsage` returns `kind: directory` or `prefix`, `coverage: truncated` without `unread_entries_only`, and `children` containing only the single branch toward `scope_prefix` (or empty when `depth: 0`).
Every `Measure` sums only files in the listing: positive counts and sizes are lower bounds, a zero size is reported as null, and a `Measure` counting no listed file has null `file_count` and null sizes with `unsized_files: 0` and `unmeasured_entries: 0` (counting the folder's own missing entry when the set includes the folder).

### Refuse other paths for entries and usage

Any path neither above nor at/under `scope_prefix` returns `INVENTORY_NOT_USABLE` (409, `reason: outside_prefix`, with `storage_id`, `inventory_id`, `scope_prefix`, and `path`), never an empty page or `not_in_inventory`.

### Refresh a path or summarize its files

- Unnamed inventory `refreshPath` reads paths at or under `scope_prefix` and refuses other non-root paths (including ancestors) with `outside_prefix` (root refresh from `inventory` is refused earlier by the source check).
- `getPathPatterns` summarizes paths at or under `scope_prefix` and refuses other paths (including ancestors) with `outside_prefix`, after its earlier checks (such as refusing a names-only Filesystem listing with `NOT_IMPLEMENTED`).

### Observe registered paths

Putting a prefix listing in use updates observations for registered paths at and under `scope_prefix` only.
First observations on `registerPath` use the listing at or under `scope_prefix` when it lists the path, and treat paths outside `scope_prefix` as having no inventory in use.

### Count registered paths in partition totals

`analyzeInventory` stores no totals for a single-prefix listing, so in `queryPaths` `partition` totals a Bucket with a prefix listing in use contributes nothing (counted in `without_stored_totals_count`, `cost_unknown_count`, `size_unknown_count`, and `allocation_unknown_count`).
For a Filesystem, after applying the standard time exceptions, paths at or under `scope_prefix` contribute normally, paths above `scope_prefix` contribute what is listed and are counted in `truncated_count`, and paths elsewhere contribute nothing and are counted in `truncated_count`.

### Count one folder of a machine

In `getMachineUsage`, a Filesystem with a prefix listing in use contributes only what it lists under the requested folder, and the answer has `coverage: truncated` without `unread_entries_only`.
