# buildFigures: rules

`buildFigures` stores figures in the record for a Bucket's registered paths,
counted from its inventory in use. `getUsage` answers the root and the
registered paths from them (*Stored figures* in getUsage.md), and
`queryPaths` totals a Bucket's paths by them (`PathGroup`).

## The checks

The checks come in this order, and the first that fails decides the answer:

1. A body that is not a `BuildFiguresRequest`, a member below its
   minimum, or `register_limit` with `register_parents` false and
   `register_min_objects` null: `INVALID_REQUEST` with the `field`.
2. No storage by that ID or slug: `STORAGE_NOT_FOUND`.
3. A Filesystem: `NOT_IMPLEMENTED`, with `storage_id` and `kind`
   (`filesystem`). A file with several names can belong to registered
   paths in different folders, which a count by name does not follow, so
   a Filesystem's paths have no stored figures.
4. No inventory in use: `INVENTORY_REQUIRED` with the reason
   `no_inventory`.
5. An imported listing of one prefix in use: `INVENTORY_NOT_USABLE` with
   the reason `outside_prefix`, `scope_prefix`, and `path` `""`. The root
   and the paths above the prefix cannot be counted from it.
6. A listing that cannot be read as recorded, or that names more than 256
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

## Stored patterns

The build also samples the names under the root and under each
registered path ending in `/` as it reads. Beside each path's stored
figures it stores the path's patterns, as `getPathPatterns` answers them
(*How the rows are made* in getPathPatterns.md). `getPathPatterns` then answers
from them with no read of the listing:

- Where the sample holds every file under the path, the summary is
  counted from it: it is what a read of the inventory answers.
- Otherwise it is an estimate (`PathPatterns.estimate`) of the
  rows of file names learned from the sample, unless a count against
  rules replaces it. `getPathPatterns` answers an estimate only for a path
  of more than 1,000,000 objects, the most it reads on request, and
  reads a path of fewer (*What is read* in getPathPatterns.md).

A path's sample is bounded: it holds at most `sample_limit` names, which
the answer reports and which is lower where the paths are many, and some
of the path's largest files besides. The figures and the patterns do not
depend on how many workers read the listing.

**Counting against rules.** A count reads every file under a path
against fixed rules, as the second pass of `getPathPatterns` does,
and its summary is counted. A build counts in this way:

- the root;
- each registered folder with no registered path below it, whose files
  are all its own;
- each registered folder of more than 1,000,000 objects, the files of the
  paths below it included.

Another registered folder has a counted summary only where its sample
holds every file. With `layout_counts`:

- `off`, the default: no count.
- `reuse`: in its one read, against the rules a build stored for the
  path before, of any inventory of the storage. See *Keeping or
  replacing stored rules*.
- `full`: against the rules learned in the first read, in a
  second read of the listing, for every such path, the folders the
  build registers included.

Counting the same files against the same rules gives the same answer
however the listing is read, and the answer a read of the inventory
gives. A count keeps the files of each row under the first 4,096
immediate folders of the path by name. Past them, the answer names no
branch it did not keep (`uncovered_branches`); its folders are capped
(`caps`, `folder_limit`), as they are for any path of more than 32. The path's folders and totals come from
its stored figures, which list the 256 folders with the most bytes. Past
256 folders, the 32 that `immediate_folders` names are among those 256.
A folder that holds only the object at its own key is counted among the
objects directly in the path, as `direct` counts it.

**Keeping or replacing stored rules.** Where a path is counted against
stored rules and its sample does not hold every file, the build also
learns new rules from the sample. The stored rules stay unless the new
ones hold more of the sampled files by more than the sample's own error.
Then the new rules are stored for the next count, and the count is still
shown. Where the new rules also hold more than the count does by that
margin, the count leaves out files the new rules hold, and their
estimate is shown instead.

Counting costs time: each path counted reads its files once more,
about as much again as the read for the root.

The build stores the rules of each estimated path and of each path it
counted. They are kept for later builds and never answered.

## Registering by object count

Each of `register_min_objects` and `register_parents` names a rule of
automatic registration, and a build applies those it is given.
`register_parents` is true unless the request says false, so a build
applies it by default. Each folder on the way down to a manual
registration then has stored figures, which answer a usage report of it
however many files it holds.

`register_min_objects` is 1,000,000 unless the request gives another
number, or null, which turns the rule off. 1,000,000 is the most files
a summary reads one by one. So every folder too large to read on request
gets stored figures, which answer its patterns and a usage report however
large it is (`getUsage`, `getPathPatterns`, *A large path*).

With `register_parents` false and `register_min_objects` null, a build
registers and unregisters nothing. A registration a rule makes is there
so that the folder has stored figures, and means nothing. Its
`registration_method` names the rule: `object_count` for
`register_min_objects`, `parent` for `register_parents`. Every other
registration is `manual`.

- With `register_min_objects`, every folder of the Bucket, a key prefix ending
  in `/`, that holds at least `register_min_objects` objects: the keys that
  begin with it, the key of the folder itself included. Every level is
  registered, a folder inside a registered one too, so every folder left
  unregistered holds fewer.
- With `register_parents`, every folder above a manual registration:
  each key prefix ending in `/` above its path, the root aside, which is
  always registered. A manual registration at an object's key has the
  folders of that key above it. The folders above an automatic
  registration are not named by this rule; with `register_min_objects` they
  hold at least as many objects, and that rule names them.

The build applies the rules anew each time:

- A folder a rule names that is not registered is registered, unless
  no path can name its key prefix, which is not UTF-8 or holds a NUL
  byte; the answer counts those in `invalid_name_count`.
- An automatic registration is kept when a rule the build applies keeps
  it. `register_parents` keeps it while it lies above a manual
  registration. `register_min_objects` keeps it while it holds at least
  half of `register_min_objects` objects, so that a folder near the
  threshold does not come and go from one build to the next. Its
  `registration_method` becomes that rule's, `object_count` when both
  keep it.
- An automatic registration that a rule the build applies made, and
  that none keeps, is unregistered: when it holds fewer than half, none
  when the folder is gone, or when the last manual registration under it
  is gone. One that a rule the build does not apply made is left as it
  is: a build with `register_min_objects` alone leaves the `parent`
  registrations, and one with `register_parents` alone the
  `object_count` ones. So is one of a method this release does not
  make.
- A manual registration is never unregistered, whatever it holds.

A request that registers the path, or writes a description, a tag or an
attribute on it, makes an automatic registration a manual one, which no
build unregisters. It answers it as a path it registered: created, with
`registered_at` and `updated_at` at the time of the request, and with
the first observation a new path gets; the stored figures stay.
Removing the description, tags or attributes again does not undo it. A
relink (`relinkPath`) drops the automatic registrations under the path
it moves and at or under its target; it refuses an automatic
registration as its path, as a folder that is not registered.

On a truncated listing, a count is a lower bound, which shows no folder
smaller than it was, nor gone. The rule by object count then registers
and unregisters nothing, and takes no registration from the rule of
parents, and the answer says `truncated`. The rule of parents needs no
count and applies.

The folders the rule by object count finds do not depend on how the
listing is read, and any `register_min_objects` of at least 1 is taken.
The folders of `register_parents` come from the registered paths in the
record. A path that the rules leave unregistered gives its own objects
to the nearest registered path above it, with no second read of the
listing (`FiguresBuild.read_count` counts a second one only for
patterns). A build that would leave the Bucket with more automatic
registrations than `register_limit`, 10,000 unless the request says,
stores nothing and answers `REGISTRATION_LIMIT` after its read.

The registrations, and the removals, are written in the one write of
the figures. A build that fails, is canceled, or stores nothing,
registers and unregisters nothing. When a path it would unregister was
made a manual one while it read, it stores nothing and answers
`INVENTORY_CONFLICT` with the reason `registrations`.

Registering a folder automatically changes no figure of a request that
leaves automatic registrations out, which takes it as a folder that is
not registered ([wire-rules](wire-rules.md#automatic-registrations)). A
request that registers an automatic registration changes no stored
figure.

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
the figures of every object at or under it, and its stored patterns.
Each operation below changes them in its own write, and keeps them
complete unless this section says otherwise.

| Operation | Figures of the path | Figures of paths above | Figures of other paths |
|---|---|---|---|
| Putting another inventory in use, or none (`StoragePatch.inventory_id`) | Cleared | Cleared | Cleared. An inventory count stores them again. |
| A new listing of the whole storage, from `createInventory` or a refresh of the root, put in use | Cleared | Cleared | Cleared. An inventory count stores them again. |
| Registering a path (`registerPath`, and every operation that registers one) | Stored, as a count of the same listing with the same registered paths would store them, with `layout_counts` `off`. At worst none: see below. | The nearest one with own figures gives up the path's objects from its own figures. Nothing else changes. | Unchanged. A registered path under it with no figures keeps none, and its objects become the new path's own. |
| Registering an automatic registration, or writing metadata on it | Unchanged | Unchanged | Unchanged |
| Unregistering a path (`unregisterPath`) | Removed, with its rules | The nearest one with own figures takes the path's own objects into its own figures. | Unchanged |
| Relinking a path (`relinkPath`) | Each path it moves, and each automatic registration it drops, is unregistered as above. Each target is registered with no figures. | As for unregistering, for each path unregistered | Unchanged |
| A refresh that writes a new version of the inventory in use, of the keys under one folder (`refreshPath`) | Each registered path at or under the folder gets its figures and rules as a count of the new version would store them, one with no figures too, but see below. | The nearest one with own figures counts, in its own figures, the new version's objects under the folder that no registered path there owns, in place of the old. Every one loses its figures of every object under it and its stored patterns, until a count. | Unchanged, carried to the new version |

A path above a refreshed folder that lost its figures of every object
under it, and its stored patterns, is answered by a usage report and
`getPathPatterns` as for figures not counted, until a count.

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

Registering a path keeps the stored patterns of every other path as they
were counted, so they can differ from what a new count stores. The
stored patterns of a path go with its stored figures, and answer only
while the figures are complete. The rules of a path stay while the path
is registered, as counting against them is exact whatever listing they
were learned from. A build, or a refresh of a folder that holds the
path, replaces them; unregistering the path removes them.
