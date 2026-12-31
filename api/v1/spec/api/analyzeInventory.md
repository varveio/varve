# analyzeInventory: rules

`analyzeInventory` reads a Bucket's inventory in use and stores totals in the
record for its registered paths. `getUsage` answers the root and the
registered paths from them (*Stored totals* in getUsage.md), and
`queryPaths` totals a Bucket's paths by them (`PathGroup`).

The read can take minutes, so the call starts the analysis and answers at
once, and the caller [polls it](wire-rules.md#long-work-is-polled):
[*Following it*](#following-it).

## The checks

These checks come before the answer, in this order, and the first that
fails decides it:

1. A body that is not an `AnalyzeInventoryRequest`, a member below its
   minimum, or `register_limit` with `register_parents` false and
   `register_min_objects` null: `INVALID_REQUEST` with the `field`.
2. No storage by that ID or slug: `STORAGE_NOT_FOUND`.
3. A Filesystem: `NOT_IMPLEMENTED`, with `storage_id` and `kind`
   (`filesystem`). A file with several names can belong to registered
   paths in different folders, which an analysis by name does not follow, so
   a Filesystem's paths have no stored totals.
4. No inventory in use: `INVENTORY_REQUIRED` with the reason
   `no_inventory`.
5. An imported listing of one prefix in use: `INVENTORY_NOT_USABLE` with
   the reason `outside_prefix`, `scope_prefix`, and `path` `""`. The root
   and the paths above the prefix cannot be counted from it.
6. An analysis of the storage on its way already, with other options or of
   the inventory in use before: `INVENTORY_IN_PROGRESS` with `storage_id`
   and `inventory_id`. One with the same options is answered with
   `changed` false.

What only the read can find is the `error` of an analysis that `failed`:

- a listing that cannot be read as recorded, or that names more than 256
  storage classes: `INVENTORY_NOT_USABLE` with the reason `unreadable`, and
  with `cause` `client_reader` too where only the client may read the
  Bucket it is in;
- more automatic registrations than `register_limit`:
  `REGISTRATION_LIMIT` ([*Registering by object count*](#registering-by-object-count));
- a change of the inventory in use or of the registered paths meanwhile:
  `INVENTORY_CONFLICT` ([*When nothing is stored*](#when-nothing-is-stored)).

## Following it

The answer is 200 with the inventory in use and `changed`, true when this
call started the analysis. The inventory's `analysis` is the one started, or
the one joined, and its `id` (`ana_…`) names it. A client follows that one:
it asks `getInventory` with that ID as the parameter `analysis`, until
`analysis.status` has ended:

| `analysis.status` | Meaning |
|---|---|
| `running` | The listing is being read. `progress` counts the objects read; with a second read, those of both. |
| `canceling` | `cancelInventory` of the inventory asked it to stop, and it has not yet. |
| `completed` | The totals are stored, and `result` is the `InventoryAnalysis`. |
| `failed` | Nothing was stored. `error` says why. |
| `canceled` | Nothing was stored. |
| `interrupted` | Nothing was stored, as the server was stopping. |

The inventory stays `completed` and in use throughout, and answers every
read as before. An analysis does not keep the storage from being listed, nor
another inventory from being put in use, which makes the analysis fail with
`INVENTORY_CONFLICT`.

A repeat while an analysis with the same options runs starts nothing, and
answers that one, with its `id`. Once it has ended, however it did, a repeat
starts a new one, with an `id` of its own.

### How long it is kept

The server process that makes an analysis keeps it in memory, and nothing of
it is in the record but the totals that a completed one stored. It keeps the
last of each storage until another of that storage starts. It keeps one that
ended before for ten minutes after its end, at most the newest 16 of a
storage, so that another client's analysis does not hide it from the client
that follows it.

`getInventory` with the parameter `analysis` shows the analysis of that ID
while it is kept, and otherwise answers as without the parameter: the last
analysis of the storage when it was of this inventory, or else null. A client
compares the `id`:

| `analysis` in the answer | What the client knows |
|---|---|
| The `id` it asked for | How its analysis stands or ended. |
| Another `id` | Another analysis has started since, and the server no longer knows how the client's ended. |
| Null | The server knows of no analysis of this inventory. While following one: it has restarted since, or another inventory of the storage was analyzed since. |

Null alone never tells which of these is the case: the inventory was never
analyzed; the server has restarted since, also after an analysis that stored
its totals; another process of the record makes or made the analysis; or
another inventory of the storage was analyzed since. It never says that there
are no stored totals. A command that opens the record itself, with no
endpoint, is such another process: it sees no analysis that a running server
makes, and `cancelInventory` through it stops none.

A client that cannot learn how its analysis ended runs it again.

## What it stores

It reads every object of the listing once, and gives each to its nearest
registered path: its exact key's, then that of each key prefix ending in
`/` above it, then the root's. For the root and every registered path it
stores, in one write:

- its own totals: the objects it is the nearest registered path of, their
  count, the sum of their known lengths, how many have no length, and the
  newest modification time, none when one of them has no time. No object
  is two paths' own, so own totals add up;
- its own totals by storage class, each with the bytes the provider bills,
  every object of known length counted as at least the class's minimum
  that the Bucket's price list gives, and that minimum;
- totals of every object at or under it, the paths below included, and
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
path's stored totals name at most 32 extensions and 256 child folders: those
with the most bytes. A folder that holds only the object at its own key
is counted among the objects directly in the path, as `getUsage` counts
it. Past 8,192 extensions under a path, it keeps those that come first by
a fixed order: names with a letter before names of digits alone, then
shorter first, then in byte order. A list that left something out says
so, and the result counts the paths whose stored totals have one in
`capped_path_count`. The result is an `InventoryAnalysis`.

The analysis also gives the inventory its `file_count`, `size_bytes` and
`unsized_files` where the inventory has no sum of the lengths. Such an
inventory is one kept in place in an object store whose objects were counted and not summed:
its `size_bytes` and `unsized_files` are null. After the analysis,
`unsized_files` counts the objects with no length, and `size_bytes` is
null only where no object has one. A
count of objects that differs from the inventory's own leaves the
inventory as it is.

## Stored patterns

The analysis also samples the names under the root and under each
registered path ending in `/` as it reads. Beside each path's stored
totals it stores the path's patterns, as `getPathPatterns` answers them
(*How the rows are made* in getPathPatterns.md). `getPathPatterns` then answers
from them with no read of the listing:

- Where the sample holds every file under the path, the summary is
  counted from it: it is what a read of the inventory answers.
- Otherwise it is an estimate (`PathPatterns.estimate`) of the
  rows of file names learned from the sample, unless an exact count
  replaces it. `getPathPatterns` answers an estimate only for a path
  of more than 1,000,000 objects, the most it reads on request, and
  reads a path of fewer (*What is read* in getPathPatterns.md).

A path's sample is bounded: it holds at most `sample_limit` names, which
the result reports and which is lower where the paths are many, and some
of the path's largest files besides. The figures and the patterns do not
depend on how many workers read the listing.

**Exact counts.** An exact count reads every file under a path
against fixed patterns, as the second pass of `getPathPatterns` does,
and its summary is counted. An analysis counts in this way:

- the root;
- each registered folder with no registered path below it, whose files
  are all its own;
- each registered folder of more than 1,000,000 objects, the files of the
  paths below it included.

Another registered folder has a counted summary only where its sample
holds every file. With `pattern_counts`:

- `sampled`, the default: no exact count.
- `known`: in its one read, against the patterns an analysis stored for
  the path before, of any inventory of the storage. Patterns stored
  under another algorithm version are not known patterns: the path is
  answered as one with none is, and the analysis learns them again. See
  *Keeping or replacing known patterns*.
- `fresh`: against the patterns learned in the first read, in a
  second read of the listing, for every such path, the folders the
  analysis registers included.

Counting the same files against the same patterns gives the same answer
however the listing is read, and the answer a read of the inventory
gives. An exact count keeps the files of each row under the first 4,096
immediate folders of the path by name. Past them, the answer names no
branch it did not keep (`uncovered_branches`); its folders are capped
(`caps`, `folder_limit`), as they are for any path of more than 32. The path's folders and totals come from
its stored totals, which list the 256 folders with the most bytes. Past
256 folders, the 32 that `immediate_folders` names are among those 256.
A folder that holds only the object at its own key is counted among the
objects directly in the path, as `direct` counts it.

**Keeping or replacing known patterns.** Where a path is counted
against known patterns and its sample does not hold every file, the
analysis also learns new patterns from the sample. The known patterns
stay unless the new ones hold more of the sampled files by more than
the sample's own error. Then the new patterns are stored for the next
analysis, and the exact count is still shown. The estimate is shown
instead only where the rows it shows hold more of the files than the
counted rows do, by that margin too; patterns it does not show take no
part in that comparison.

Counting costs time: each path counted reads its files once more,
about as much again as the read for the root.

The analysis stores the patterns it counts by for each estimated path
and each path it counted in a full read. They are kept for later analyses and
are not answered as such.

## Registering by object count

Each of `register_min_objects` and `register_parents` names a rule of
automatic registration, and an analysis applies those it is given.
`register_parents` is true unless the request says false, so an analysis
applies it by default. Each folder on the way down to a manual
registration then has stored totals, which answer a usage report of it
however many files it holds.

`register_min_objects` is 1,000,000 unless the request gives another
number, or null, which turns the rule off. 1,000,000 is the most files
a summary reads one by one. So every folder too large to read on request
gets stored totals, which answer its patterns and a usage report however
large it is (`getUsage`, `getPathPatterns`, *A large path*).

With `register_parents` false and `register_min_objects` null, an analysis
registers and unregisters nothing. A registration a rule makes is there
so that the folder has stored totals, and means nothing. Its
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

The analysis applies the rules anew each time:

- A folder a rule names that is not registered is registered, unless
  no path can name its key prefix, which is not UTF-8 or holds a NUL
  byte; the result counts those in `invalid_name_count`.
- An automatic registration is kept when a rule the analysis applies keeps
  it. `register_parents` keeps it while it lies above a manual
  registration. `register_min_objects` keeps it while it holds at least
  half of `register_min_objects` objects, so that a folder near the
  threshold does not come and go from one analysis to the next. Its
  `registration_method` becomes that rule's, `object_count` when both
  keep it.
- An automatic registration that a rule the analysis applies made, and
  that none keeps, is unregistered: when it holds fewer than half, none
  when the folder is gone, or when the last manual registration under it
  is gone. One that a rule the analysis does not apply made is left as it
  is: an analysis with `register_min_objects` alone leaves the `parent`
  registrations, and one with `register_parents` alone the
  `object_count` ones. So is one of a method this release does not
  make.
- A manual registration is never unregistered, whatever it holds.

The result counts what it registered and unregistered, and names the first
1,000 of each in `registered_paths` and `removed_paths`.

A request that registers the path, or writes a description, a tag or an
attribute on it, makes an automatic registration a manual one, which no
analysis unregisters. It answers it as a path it registered: created, with
`registered_at` and `updated_at` at the time of the request, and with
the first observation a new path gets; the stored totals stay.
Removing the description, tags or attributes again does not undo it. A
relink (`relinkPath`) drops the automatic registrations under the path
it moves and at or under its target; it refuses an automatic
registration as its path, as it refuses a folder that is not registered.

On a truncated listing, a count is a lower bound, which shows no folder
smaller than it was, nor gone. The rule by object count then registers
and unregisters nothing, and takes no registration from the rule of
parents, and the result says `truncated`. The rule of parents needs no
count and applies.

The folders the rule by object count finds do not depend on how the
listing is read, and any `register_min_objects` of at least 1 is taken.
The folders of `register_parents` come from the registered paths in the
record. A path that the rules leave unregistered gives its own objects
to the nearest registered path above it, with no second read of the
listing (`InventoryAnalysis.read_count` counts a second one only for
patterns). An analysis that would leave the Bucket with more automatic
registrations than `register_limit`, 10,000 unless the request says,
stores nothing and fails with `REGISTRATION_LIMIT` after its read.

The registrations, and the removals, are written in the one write of
the totals. An analysis that fails, is canceled, or stores nothing,
registers and unregisters nothing. When a path it would unregister was
made a manual one while it read, it stores nothing and fails with
`INVENTORY_CONFLICT` with the reason `registrations`.

Registering a folder automatically changes no total of a request that
hides automatic registrations, which counts its objects as they counted
before ([wire-rules](wire-rules.md#automatic-registrations)). A
request that registers an automatic registration changes no stored
total.

## When nothing is stored

Nothing is stored until every object is read, and the read locks nothing:
other requests go on while it reads. The write can find that the
inventory in use, or its manifest, is not the one read, or that a path
was registered or unregistered since the read began. It then stores
nothing and fails with `INVENTORY_CONFLICT`, with `storage_id`,
`expected_inventory_id` (the inventory read), `inventory_id` (the one in
use, or null), and `reason`: `inventory` or `registrations`. Running it
again analyzes the current ones.

## When stored totals are cleared

The stored totals belong to the inventory and the registered paths they
were analyzed for. A path's stored totals are its own totals, by storage
class too, the totals of every object at or under it, and its stored patterns.
Each operation below changes them in its own write, and keeps them
complete unless this section says otherwise.

| Operation | Totals of the path | Totals of paths above | Totals of other paths |
|---|---|---|---|
| Putting another inventory in use, or none (`StoragePatch.inventory_id`) | Cleared | Cleared | Cleared. An inventory analysis stores them again. |
| A new listing of the whole storage, from `createInventory`, put in use | Cleared | Cleared | Cleared. An inventory analysis stores them again. |
| Registering a path (`registerPath`, and every operation that registers one) | Stored, as an analysis of the same listing with the same registered paths would store them, with `pattern_counts` `sampled`. At worst none: see below. | The nearest one with own totals gives up the path's objects from its own totals. Nothing else changes. | Unchanged. A registered path under it with no totals keeps none, and its objects become the new path's own. |
| Registering an automatic registration, or writing metadata on it | Unchanged | Unchanged | Unchanged |
| Unregistering a path (`unregisterPath`) | Removed, with its known patterns | The nearest one with own totals takes the path's own objects into its own totals. | Unchanged |
| Relinking a path (`relinkPath`) | Each path it moves, and each automatic registration it drops, is unregistered as above. Each target is registered with no totals. | As for unregistering, for each path unregistered | Unchanged |
| A refresh that writes a new version of the inventory in use, of the keys under one folder (`refreshPath`) | Each registered path at or under the folder gets its totals and known patterns as an analysis of the new version would store them, one with no totals too, but see below. | The nearest one with own totals counts, in its own totals, the new version's objects under the folder that no registered path there owns, in place of the old. Every one loses its totals of every object under it and its stored patterns, until an analysis. | Unchanged, carried to the new version |

A path above a refreshed folder that lost its totals of every object
under it, and its stored patterns, is answered by a usage report and
`getPathPatterns` as a path with no stored totals is, until an analysis.

Where an operation cannot keep the totals exact, the user-visible
outcome is one of these:

- A registration that cannot read the listing, or cannot keep the
  totals exact, registers the path with no stored totals. Its objects
  stay the own objects of the nearest registered path above it that has
  them, every other path keeps its own, and own totals still add up to
  the root's. An analysis stores its totals.
- A refresh can leave a registered path in the folder with no totals,
  as a relink leaves its target, where giving them would leave the path
  above the folder unable to tell its newest modification time. The path
  above then keeps its objects.
- A refresh that cannot keep the totals complete clears the totals of
  the registered paths at, under and above the folder. The totals of
  the storage are then no longer complete, and none is used until an
  analysis.
- An unregistration or a relink whose path above counted a storage
  class at another minimum leaves the totals of the storage no longer
  complete, until an analysis.
- Where what an operation read and what is stored disagree on the same
  objects, the totals of the storage are no longer complete, until an
  analysis.

Registering a path keeps the stored patterns of every other path as they
were stored, so they can differ from what a new analysis stores. The
stored patterns of a path go with its stored totals, and answer only
while the totals are complete. A release that finds patterns another
way answers them as they were stored, and says so
(`PathPatterns.outdated_algorithm`). The known patterns of a path stay while
the path is registered, as counting against them is exact whatever
listing they were learned from. An analysis, or a refresh of a folder
that holds the path, replaces them; unregistering the path removes
them.
