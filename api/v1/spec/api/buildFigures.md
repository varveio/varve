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
- figures of every object at or under it, the paths below included: by
  size, age at the listing's end, extension, calendar month of
  modification in UTC, storage class, and immediate child folder, the 256
  largest by storage class and the rest added up, with its folder markers
  and its objects directly in the path by storage class, and no name of
  an object;
- the observation of the root and of every registered path, as putting
  the inventory in use reads them (`StoragePatch.inventory_id`, step 3),
  published by the same rules in the same write, but that a path whose
  own object has no length keeps the observation it has, where putting
  the inventory in use is refused, and that a listing that left something
  out marks every path `truncated`, a managed listing's included.

Each figure has the inventory's coverage: with `truncated`, it is a lower
bound. A count of zero is a count. Every figure stored beside a name of a
size band, extension, month, class or folder holds every object of it. A
path's stored figures name at most 32 extensions and 256 child folders: those
with the most bytes. A folder that holds only the object at its own key
is counted among the objects directly in the path, as `getUsage` counts
it; where the list of child folders left one unnamed, those objects are
a lower bound too. Past 8,192 extensions under a path it keeps those
that come first by a fixed order: names with a letter before names of
digits alone, then shorter first, then in byte order. A list that left something out says so, and
the answer counts the paths whose figures have one in `capped_path_count`.
The answer is a `FiguresBuild`.

It also gives the inventory its `file_count`, `size_bytes` and
`unsized_files` when it has no sum of the lengths: an import that
counted the objects without summing them, whose `size_bytes` is null
and every file in `unsized_files`, then has the sum the count gives,
`size_bytes` null only where no object has a length. A count of
objects that differs from the inventory's own leaves it as it is.

## Stored layouts

The build also samples the names under the root and under each
registered path ending in `/` as it reads, and stores, beside each
path's stored figures, their stored layouts as `getLayouts` answers them
(*How the rows are made* in getLayouts.md), which then answers
from it with no read of the listing:

- Where the sample holds every file under the path, the summary is
  counted from it: it is what a read of the inventory answers.
- Otherwise it is an estimate (`PathLayouts.estimate`) of the
  rows of file names learned from the sample, unless a count against
  rules replaces it. `getLayouts` answers an estimate only for a path
  of more than 1,000,000 objects, the most it reads on request, and
  reads a path of fewer (*What is read* in getLayouts.md).

A sample holds at most `sample_limit` names: 4,096, or fewer where
the paths are many, so that the samples of every path hold about
4,000,000 names at most, about 0.8 GB, but never fewer than 256 a
path. Past 15,625 paths, the root included, each sample holds 256
names and the samples hold 256 for each path, more than 4,000,000 in
all: 5,120,000 for 20,000 paths. Each sample also holds the names of
up to 32 of its largest files besides, up to 32 more names a path:
640,000 more for 20,000 paths. The figures and the layouts are the
same whatever the lanes that read the listing.

**Counting against rules.** A count reads every file under a path
against fixed rules, as the second pass of `getLayouts` does,
and its summary is counted. A build counts in this way the root,
each registered folder with no registered path below it, whose files
are all its own, and each registered folder of more than 1,000,000
objects, the files of the paths below it included; another
registered folder has a counted summary only where its sample holds
every file. With `layout_counts`:

- `off`, the default: no count.
- `reuse`: in its one read, against the rules a build stored for the
  path before, of any inventory of the storage. See *Keeping or
  replacing stored rules*.
- `full`: against the rules learned in the first read, in a
  second read of the listing, for every such path, the folders the
  build registers included.

A count bounds the evidence of a numeric field by the objects of the
listing it reads, not by those the rules were learned from, so that
counting the same files gives the same answer on any lanes, and as a
read of the inventory does. A count keeps the files of each row under
the first 4,096 immediate folders of the path by name: past them the
answer says its folders are capped (`caps`, `folder_limit`), and names
no branch it did not keep (`uncovered_branches`). It takes the path's
folders and totals from the stored figures the build counts, which list the
256 folders with the most bytes: past 256 folders, the 32 that
`immediate_folders` names are among those 256, and a folder that holds
only the object at its own key is counted among the objects directly
in the path, as `direct` counts it.

**Keeping or replacing stored rules.** Where a sample does not hold
every file of a path counted against stored rules, the build learns
rules from it too and measures both sets on that one sample, repeated
folders included, as an estimate's shares are made. The stored rules
stay unless the new ones hold more of the files by more than the
sample's own error: three standard errors of a share near a half,
0.094 with 256 names, 0.023 with 4,096, and never less than 0.02.
Where they do, the new rules are stored for the next count, and the
count is still shown, unless the new rules also hold more than the
count does by that margin: then the count leaves out files the new
rules hold, and their estimate is shown.

Counting costs time: each path counted reads its files once more,
about as much again as the read for the root.

The build stores the rules of each estimated path and of each path it
counted. They are kept for later builds and never answered.

## Registering by object count

Each of `register_min_objects` and `register_parents` names a rule of
automatic registration, and a build applies those it is given.
`register_parents` is true unless the request says false, so a build
applies it by default: each folder on the way down to a manual
registration then has stored figures, which answer a usage report of it
however many files it holds. `register_min_objects` is 1,000,000 unless
the request gives another number or null, which turns the rule off:
1,000,000 is the most files a summary reads one by one, so every folder
too large for it to read on request gets stored figures, which answer
the layouts of it and a usage report however large it is (`getUsage`,
`getLayouts`, *A large path*).
With `register_parents` false and `register_min_objects` null, a build
registers and unregisters nothing. A
registration a rule makes is there so that the folder has stored
figures, and means nothing; its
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
  it: `register_parents` while it lies above a manual registration, and
  `register_min_objects` while it holds at least half of `register_min_objects`
  objects, so that a folder near the threshold does not come and go from
  one build to the next. Its `registration_method` becomes that rule's,
  `object_count` when both keep it.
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
smaller than it was, nor gone: the rule by object count registers and
unregisters nothing, and takes no registration from the rule of
parents, and the answer says `truncated`. The rule of parents needs no
count and applies.

The build reads the listing in key order, so it knows each folder's
objects exactly once its keys are past, and keeps a folder of at least
`register_min_objects` objects as a path of the figures as it reads: the
folders found do not depend on how the listing is read, and any
`register_min_objects` of at least 1 is taken. The folders of
`register_parents` come from the record, and the build counts them as
it reads. A path that the rules then leave unregistered gives its own
objects to the nearest registered path above it, with no second read
(`FiguresBuild.read_count` counts a second one only for layouts). A build that would leave the Bucket with more
automatic registrations than `register_limit`, 10,000 unless the
request says, stores nothing and answers `REGISTRATION_LIMIT` after its
read.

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
other requests go on while it reads. When the write finds that the inventory in use, or
its manifest, is not the one read, or that a path was registered or
unregistered since the read began, it stores nothing and answers
`INVENTORY_CONFLICT` with `storage_id`, `expected_inventory_id` (the
inventory read), `inventory_id` (the one in use, or null), and `reason`:
`inventory` or `registrations`. Running it again counts the current ones.

## When stored figures are cleared

The figures belong to the inventory and the registered paths they were
counted for:

- Putting another inventory in use, or none, clears every stored figure of
  the storage, a new listing of the whole storage included: an inventory
  count of it stores them again.
- A refresh that writes a new version of the inventory in use, of the keys
  under one folder, keeps them complete, in the write of the version: it
  counts those keys in the version it replaces and in the new one, and
  stores, as a count of the new version would, the own figures, by
  storage class too, of every registered path under the folder and of the
  folder where it is registered, with their figures of every object under
  them, stored layouts and rules, and the own figures of the nearest
  registered path above the folder that has them, which owns the objects
  under the folder no registered path there owns. A registered path
  there with no stored figures, as a relink leaves its target, gets
  them so, and the path that held its objects gives them up, but where
  that path is the one above the folder and would then not tell its
  newest time, as the next item says: each such path there with no
  registered path with figures above it in the folder then keeps none,
  and the path above keeps its objects. The figures of every
  object under each registered path above the folder, and its stored
  layouts, are no longer stored, their objects having changed: a usage
  report and the layouts of such a path are answered as for figures not
  counted, until a count. Every other figure stays.
- Such a refresh clears the figures of the registered paths at, under and
  above the folder, and the figures are no longer complete, where the
  version does not keep the others, where the keys of the version replaced
  and the stored figures disagree, and where the objects it removed held
  every own object of the path above modified at its newest time, or one
  with no time, and it added none as new, so that the newest time left
  there is not known.

Registering or unregistering a path keeps them complete and exact, in the
write of the registration:

- Registering a path reads, from the inventory in use, the keys at or
  under it alone, in key order (`registerPath`), and stores its figures
  as a count of the same listing with the same registered paths would:
  its own figures and by storage class, the figures of every object at
  or under it, and its stored layouts and rules, of a sample of the
  `sample_limit` those paths set, with `layout_counts` `off`. Its own
  objects are no longer those of the nearest registered path above it
  that has own figures, which keeps the rest. Every other stored figure
  stays, no other subtree changing: the stored layouts of the other
  paths keep the sample they were counted from, and a path counted
  against rules keeps its count, where a new count may sample fewer
  names, or no longer count a path that now has one registered below
  it.
- Where the objects it takes hold every own object of that path above
  modified at its newest time, or one with no time, beside others, the
  figures do not tell the newest time left there: the read is of the
  keys at or under that path instead, where it holds at most 1,000,000
  objects.
- Where the read cannot be made, or cannot keep them exact, the path
  has no stored figures, and its objects stay the own objects of the
  nearest registered path above it that has them: every other path keeps
  its own, and own figures still add up to the root's. This is so when
  the listing cannot be read by this server, when a registered path
  under it gained or lost own figures during the read, when the newest
  time left above is not told and that path holds more than 1,000,000
  objects, and when the path above counted a storage class at another
  minimum. A count stores its figures.
- Unregistering a path gives its own objects to the nearest registered
  path above it that has own figures. Its other figures go with it.
- A relink (`relinkPath`) unregisters each path it moves, and the
  automatic registrations it drops, so, and registers each target with
  no stored figures.
- Where what was read and what is stored disagree on the same objects,
  the figures are no longer complete, until a count.

The stored layouts of a path go with its stored figures, and answer only
while the figures are complete. The rules of a path stay through all
of this, as counting against them is exact whatever listing they were
learned from: unregistering the path removes them, and a build
replaces them.
