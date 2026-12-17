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
Each operation below changes them in its own write, and keeps them
complete unless this section says otherwise.

| Operation | Figures of the path | Figures of paths above | Figures of other paths |
|---|---|---|---|
| Putting another inventory in use, or none (`StoragePatch.inventory_id`) | Cleared | Cleared | Cleared. An inventory count stores them again. |
| A new listing of the whole storage, from `createInventory` or a refresh of the root, put in use | Cleared | Cleared | Cleared. An inventory count stores them again. |
| Registering a path (`registerPath`, and every operation that registers one) | Stored, as a count of the same listing with the same registered paths would store them. At worst none: see below. | The nearest one with own figures gives up the path's objects from its own figures. Nothing else changes. | Unchanged. A registered path under it with no figures keeps none, and its objects become the new path's own. |
| Unregistering a path (`unregisterPath`) | Removed | The nearest one with own figures takes the path's own objects into its own figures. | Unchanged |
| Relinking a path (`relinkPath`) | Each path it moves is unregistered as above. Each target is registered with no figures. | As for unregistering, for each path unregistered | Unchanged |
| A refresh that writes a new version of the inventory in use, of the keys under one folder (`refreshPath`) | Each registered path at or under the folder gets its figures as a count of the new version would store them, one with no figures too, but see below. | The nearest one with own figures counts, in its own figures, the new version's objects under the folder that no registered path there owns, in place of the old. Every one loses its figures of every object under it, until a count. | Unchanged, carried to the new version |

A path above a refreshed folder that lost its figures of every object
under it is answered by a usage report as for figures not counted, until
a count.

Where an operation cannot keep the figures exact, the user-visible
outcome is one of these:

- A registration that cannot read the listing, or cannot keep the
  figures exact, registers the path with no stored figures. Its objects
  stay the own objects of the nearest registered path above it that has
  them, every other path keeps its own, and own figures still add up to
  the root's. A count stores its figures.
- A refresh can leave a registered path in the folder with no figures,
  as a relink leaves its target, where giving them would leave the path
  above the folder unable to tell its newest modification time. The path
  above then keeps its objects.
- A refresh that cannot keep the figures complete clears the figures of
  the registered paths at, under and above the folder. The figures of
  the storage are then no longer complete, and none is used until a
  count.
- An unregistration or a relink whose path above counted a storage
  class at another minimum leaves the figures of the storage no longer
  complete, until a count.
- Where what an operation read and what is stored disagree on the same
  objects, the figures of the storage are no longer complete, until a
  count.
