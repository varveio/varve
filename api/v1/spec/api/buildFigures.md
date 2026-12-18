# buildFigures: rules

`buildFigures` stores figures in the record for a Bucket's registered paths,
counted from its inventory in use. `getUsage` answers the root and the
registered paths from them (*Stored figures* in getUsage.md), and
`queryPaths` totals a Bucket's paths by them (`PathGroup`).

## The checks

The checks come in this order, and the first that fails decides the answer:

1. No storage by that ID or slug: `STORAGE_NOT_FOUND`.
2. A Filesystem: `NOT_IMPLEMENTED`, with `storage_id` and `kind`
   (`filesystem`). A file with several names can belong to registered
   paths in different folders, which a count by name does not follow, so
   a Filesystem's paths have no stored figures.
3. No inventory in use: `INVENTORY_REQUIRED` with the reason
   `no_inventory`.
4. An imported listing of one prefix in use: `INVENTORY_NOT_USABLE` with
   the reason `outside_prefix`, `scope_prefix`, and `path` `""`. The root
   and the paths above the prefix cannot be counted from it.
5. A listing that cannot be read as recorded, or that names more than 256
   storage classes: `INVENTORY_NOT_USABLE` with the reason `unreadable`.

## What it stores

It reads every object of the listing once, and gives each to its nearest
registered path: its exact key's, then that of each key prefix ending in
`/` above it, then the root's. For the root and every registered path it
stores, in one write:

- its own figures: the objects it is the nearest registered path of, their
  count, the sum of their known lengths, how many have no length, and the
  newest modification time, none when one of them has no time. No object
  is two paths' own, so own figures add up;
- its own figures by storage class, each with the bytes the provider bills,
  every object of known length counted as at least the class's minimum
  that the Bucket's price list gives, and that minimum;
- figures of every object at or under it, the paths below included, and
  no name of an object. They are by size, age at the listing's end,
  extension, calendar month of modification in UTC, storage class, and
  immediate child folder: the 256 largest by storage class and the rest
  added up. They also hold its folder markers, and its objects directly
  in the path by storage class;
- the observation of the root and of every registered path, as putting
  the inventory in use reads them (`StoragePatch.inventory_id`, step 3),
  published by the same rules in the same write. A path whose own object
  has no length keeps the observation it has, where putting the inventory
  in use is refused. A listing that left something out marks every path
  `truncated`, a managed listing's included.

Each figure has the inventory's coverage: with `truncated`, it is a lower
bound. A count of zero is a count. Every figure stored beside a name of a
size band, extension, month, class or folder holds every object of it. A
path's stored figures name at most 32 extensions and 256 child folders: those
with the most bytes. A folder that holds only the object at its own key
is counted among the objects directly in the path, as `getUsage` counts
it. Past 8,192 extensions under a path, it keeps those that come first by
a fixed order: names with a letter before names of digits alone, then
shorter first, then in byte order. A list that left something out says
so, and the answer counts the paths whose figures have one in
`capped_path_count`. The answer is a `FiguresBuild`.

The build also gives the inventory its `file_count`, `size_bytes` and
`unsized_files` where the inventory has no sum of the lengths. Such an
inventory is an import that counted the objects without summing them:
its `size_bytes` is null and every file is in `unsized_files`. After the
build, its `size_bytes` is null only where no object has a length. A
count of objects that differs from the inventory's own leaves the
inventory as it is.

## When nothing is stored

Nothing is stored until every object is read, and the read locks nothing:
other requests go on while it reads. The write can find that the
inventory in use, or its manifest, is not the one read, or that a path
was registered or unregistered since the read began. It then stores
nothing and answers `INVENTORY_CONFLICT` with `storage_id`,
`expected_inventory_id` (the inventory read), `inventory_id` (the one in
use, or null), and `reason`: `inventory` or `registrations`. Running it
again counts the current ones.

## When stored figures are cleared

The figures belong to the inventory and the registered paths they were
counted for. A path's figures are its own figures, by storage class too,
and the figures of every object at or under it.
Each operation below changes them in its own write, and leaves the
figures of the storage no longer complete: none is used until a count
(`getUsage`, *Stored figures*).

| Operation | Figures of the path | Figures of paths above | Figures of other paths |
|---|---|---|---|
| Putting another inventory in use, or none (`StoragePatch.inventory_id`) | Cleared | Cleared | Cleared. An inventory count stores them again. |
| A new listing of the whole storage, from `createInventory` or a refresh of the root, put in use | Cleared | Cleared | Cleared. An inventory count stores them again. |
| Registering a path (`registerPath`, and every operation that registers one) | None | The nearest one loses its own figures, its own objects changing. Its figures of every object under it stay. | Unchanged |
| Unregistering a path (`unregisterPath`) | Removed | As for registering | Unchanged |
| Relinking a path (`relinkPath`) | Each path it moves is unregistered, and each target registered, as above | As for registering, for each path registered or unregistered | Unchanged |
| A refresh that writes a new version of the inventory in use, of the keys under one folder (`refreshPath`) | Each registered path at or under the folder: cleared | Cleared | Carried to the new version, or cleared where the version does not keep the others |
