# getPathPatterns: rules

A request summarizes one path: the files under a Filesystem folder or the keys under a Bucket path.
The path need not be registered. Each of the few rows gives a pattern such as
`runs/run-{1}/checkpoints/step-{2}.safetensors` and the files and bytes that match it.
The answer gives what the rows together cover and what lies outside them.
The operation stores nothing in the record: no row, no pattern and no figure.
The next request works its answer out again, but where `analyzeInventory` stored the path's patterns.

## What is read

With omitted `source` or `source=inventory`, read the inventory in use.
The root or a registered path of a Bucket may have stored totals that
are complete (*Stored totals* in getUsage.md), an automatic registration
among them (*Automatic registrations* in wire-rules.md). Answer it from the
patterns `analyzeInventory` stored beside those figures, where it stored some,
and read no listing: no limit of the read applies. A counted answer is
given whatever the files under the path. An estimate
(`PathPatterns.estimate`; *Stored patterns* in analyzeInventory.md) is given
only for a path of more than 1,000,000 objects. A path of fewer whose
stored patterns are an estimate is read as a path with none is, and
its answer counted. Where that read is refused, the estimate is the
answer: by a read-only server that reads no inventory kept in an object
store (`Server`, *A read-only server*), or as a listing that cannot be
read as recorded.
Any other path of a Bucket counted to hold more than 1,000,000 objects is not read unless `read_large` asks for the read ([A large path](#a-large-path)).
With either inventory request and no inventory in use, return `INVENTORY_REQUIRED` with reason `no_inventory` without opening a folder or contacting a provider.

With `source=live`, list the folder of a reachable Filesystem on the server's own machine with live listing enabled into a temporary inventory outside the record.
For a live request, apply the rules for a Filesystem to that temporary inventory and remove it on every exit.
For a Bucket with live listing enabled, list the requested prefix once and reuse its rows for both passes.
A live answer has a null `inventory_id`.
A live request for a path of a Filesystem that is no folder, or that is at or below a folder on another filesystem, is refused with `INVALID_PATH`, whose `reason` is `not_a_folder` or `nested_mount`.

## The checks

The first check that fails decides the answer.

1. **Parameters.** A parameter the operation does not take gives `INVALID_REQUEST`, and so does `read_large=true` with `source=live`.
2. **Storage.** If the storage does not exist, return `STORAGE_NOT_FOUND`. `read_large=true` for a Filesystem gives `INVALID_REQUEST`.
3. **Inventory in use.** For omitted `source` or `source=inventory`, apply the checks in order as for `getUsage`, with the prefix exception below.

   | First matching condition for an inventory request | Refusal |
   |---|---|
   | No inventory in use | `INVENTORY_REQUIRED` with reason `no_inventory`. |
   | A path of a Filesystem under which the record counts more than 1,000,000 files | `PATH_PATTERNS_READ_LIMIT` before opening the listing. See [How much it reads](#how-much-it-reads). |
   | Without `read_large=true`, a path of a Bucket with no stored answer that the inventory in use covers and that the record or the inventory's key index counts more than 1,000,000 objects under | `PATH_PATTERNS_READ_LIMIT` with a `reason`, having read no object. See [A large path](#a-large-path). |
   | The listing cannot be read as recorded | `INVENTORY_NOT_USABLE` with reason `unreadable`. |
   | A Filesystem listing of names alone | `NOT_IMPLEMENTED`. |
   | A single-prefix import with the requested path outside its prefix, including above it | `INVENTORY_NOT_USABLE` with reason `outside_prefix` and that reason's `details`. See [What is read while it is in use](commitInventory-prefix.md#what-is-read-while-it-is-in-use). |

4. **During the read.** Whichever limit the read meets first decides the answer.

   - Inventory time limit: `PATH_PATTERNS_TIME_LIMIT`.
   - Entry limit: `PATH_PATTERNS_READ_LIMIT`.
   - Filesystem limit on files with several names: `INVENTORY_NOT_USABLE` with the reason `multi_name_limit`.

## Which files

Count every file at or under the path, including the files of the registered paths below it.
For a key prefix or the Bucket root, this is the set `getUsage` counts in `subtree` for the same path.

A path under which the inventory lists nothing is no failure: its counts and sizes are 0, it has no row, and `abstained` is true.
That holds for every path when the inventory in use lists the whole Bucket.
For an imported listing of one prefix, it holds for a path at or under the prefix and for no other.
See `commitInventory`, [Refresh a path or summarize its files](commitInventory-prefix.md#refresh-a-path-or-summarize-its-files).

Outside the imported prefix, including above it and at the root, the listing has part of the requested path or nothing.
[Check 3](#the-checks) refuses the request.
Such a path is never answered with counts of 0, nor with the files of the prefix as though they were all that it holds.

## A folder of a Filesystem

Count regular files at or under the Filesystem folder in the selected listing, including the temporary listing for a live request.
A directory, a symbolic link or any other nonregular entry is no file and appears in no row and no `file_count`.
The operation follows no link. It counts a nonregular entry's own blocks where `getUsage` counts them (`PathPatterns`, [Which size](schemas/PathPatterns.md)).

For a file with several names (hard links), count it in `subtree` and in each folder as `getUsage` does: once in each that holds one of its names.
In the rows and `outside`, count it once under the first of its names at or under the requested folder, comparing the bytes of the listing's keys.
That name stands for the file in both reads of [How the rows are made](#how-the-rows-are-made).
It alone is sampled and matched, counted in a row or in `outside`, shown as an example and counted in a field.
Ignore any name outside the requested folder. A summary of a folder below it chooses again within that folder.
Two folder summaries may therefore each count a file that has a name in both.

The read remembers at most 1,000,000 distinct files with several names, the limit `getUsage` has: at the next one it is refused with `INVENTORY_NOT_USABLE` and the reason `multi_name_limit`, and answers no patterns.

| Entry in the Filesystem listing | What the read counts |
|---|---|
| An entry the listing could not read | Leave it out. |
| A file whose number of names the listing omits or records as 0 | Leave it out. |
| A file with several names for which the listing lacks the device, the inode or both | Leave it out. The pair identifies which names are one file. |
| A folder whose device the listing does not establish | Leave out the folder and everything under it. |
| A verified folder on another device | The folder and everything under it are outside the Filesystem and contribute nothing. |
| A file the listing records with one name | Counting this file requires neither a device nor an inode. |

`coverage` and `unread_entries_only` are of the files under the path, as in `getUsage`.
An inventory that left out nothing but unread entries, and records the place of each, is `full` for a path that none of them bears on: none lies at or under it, and it lies under none.
It is `truncated` for any other path, and `unread_entries_only` counts those that bear on it.
Where the places are not recorded, or the inventory left out something else, the coverage is the inventory's for every path.
Besides, it is `truncated` whenever the read leaves out a file or a folder on this Filesystem or of unknown device for one of the reasons above, though the inventory records `full`.

A file's size is its space on disk, which the listing records as it does for `getUsage`.
Every figure gives `allocated_bytes` beside the lengths in `size_bytes`.
Every step that compares, ranks or shares bytes uses space on disk and never length (`PathPatterns`, [Which size](schemas/PathPatterns.md)).
A file with several names takes its space once, under the name that counts it.

A listing of names alone records no length and does not identify which names are one file.
It cannot serve the read. The request returns `NOT_IMPLEMENTED` with a message saying that patterns are not supported for a listing of names alone.
Its `details` has `storage_id` and `kind`, which is `filesystem`.

## How the rows are made

1. **Learn patterns from file names.** Use every eligible name when there are at most 65,536.
   Otherwise use a sample of 65,536. In that sample, reserve up to 32 places for the largest eligible files.
   Fill the remaining places evenly, drawing the same names whatever order the inventory is read in (`sampled_file_count`, and the cap `sample_limit`).
2. **Count against fixed candidates.** Fix the patterns found in step 1 (`candidate_count`) as the candidates, or 50 of them when there are more.
   Read every file under the path once more and count it against all of them.
   Two candidates that would be written as one pattern are joined into one where their names allow it; where they do not, at most one of them goes on to the last step, the others are no row, and the answer says so (`caps`, `ambiguous_title`).
3. **Choose at most 15 groups for the rows.** Choose by each group's counted files and bytes, never by its share of the sample.
   A group is one candidate, or up to four whose patterns differ only in an ending of the name, as `.bam` and `.bam.bai` do.
   A client may show these as one pattern with its endings. An answer has at most 50 rows.

   The 15 are those counted to have the most, but for an exchange: where they would leave a folder directly under the path with no row at all, though it holds a twentieth or more of the bytes under the path, a group with files in that folder takes the place of one of the 15 that has fewer bytes, once for such a folder.
   It does so only where the rows still hold enough files to be shown as the path's patterns (`abstained`) and no other such folder loses its only rows by it.

A candidate that is not chosen is no row, and its files are counted in `outside`.
Which rows appear may depend on a sample. No count or size does.
The operation computes every `Measure` over all the files the inventory lists under the path. None is an estimate, but in a stored estimate, which counts no row (`PathPatterns.estimate`).
A file is counted in at most one row, and a file that matches none is counted in `outside`.
In `file_count` and `size_bytes`, `covered` and `outside` add up to `subtree`.
On a Filesystem, include `other_entries` in that sum for `allocated_bytes`.
The same inventory gives the same answer, whatever order it is read in.

## Folders alike inside

In a row of file names, sibling folders that hold paths of the same forms may be one varying part though their own names are spelled apart: where the runs `llama-7b-lr3e-4`, `qwen-ft-v2` and `baseline` each hold numbered `step-01/model.pt` and `step-01/optim.pt`, a row is `runs/{1}/step-{2}/model.pt`.
There must be three such folders or more, and four in five of the siblings compared must be alike.
What four in five of them hold must be two forms or more, one of which varies, or one form that varies in two places, or three fixed paths that are no descriptors: folders that share only `step-{1}.pt` keep a row each.
A folder whose name is a number, a date, an identifier or `key=value`, a hidden folder and a folder named as a descriptor are not compared, and more than half of the siblings must be compared.
Siblings whose names already group by their spelling keep those groups: where a spelling has two of them or more on average, or one spelling has more than half.

## Repeated folders

Sibling folders whose subtrees repeat one another, whatever their names, may be one candidate: a row of repeated folders.
Its pattern ends in a field of type `relative_path` (`PathPatternRow.pattern`).
Step 1 finds these candidates in the same names it learns the rows of file names from.

The `relative_path` field starts at a component and holds the rest of the name, including the file's name and extension.
It holds one or more components, counting an empty component (`qc//`) as one.
Repeated folders whose names all spell `key=value` with one key keep the key as text (`day={1}/{2}`).
The field's `distinct` and `top_values` count the rest of each name as spelled.

### Which folders are one candidate

Within one folder, compare the relative paths under its sibling folders, at most 512 of them, those with the most names learned.
Read each relative path as its form, with the sibling's own name, where it stands inside, taken for a mark.
`S1/bamQC/S1/css/jquery.js` under `S1/` has the form of `S2/bamQC/S2/css/jquery.js` under `S2/`.
Siblings are one candidate only when all of these hold:

- the forms that every one of them has hold at least half of the names learned under each;
- those forms hold at least two of the names learned under each;
- there are at least two such forms.

Two folders that share nothing are therefore never joined through a third.

### When the candidate is kept

Weigh the candidate against the groups that the rows of file names would make of those names (`group`).
Its files are the names whose form two siblings or more share.

Bytes are tested, in steps 1 and 2, only where the sizes of all of those files are known and not all zero.
Otherwise both steps go by files alone, and in step 2 by names outside the folders.

1. Keep it only when the four groups that hold the most of its files hold fewer than half of them, and the four that hold the most of their bytes hold fewer than half of the bytes.
2. A group that holds a quarter or more of those files, or a quarter or more of their bytes, or that also holds names outside those folders, keeps its own names. The candidate leaves out their forms.
   Where a group keeps its names only for those outside the folders, and holds fewer names outside than inside them, weigh too the candidate that takes the forms of every such group, applying steps 3 and 4 to both.
   That candidate leaves the rows of those groups out of the answer, and their names outside the folders are counted in the row of file names that accepts them next, or in `outside`.
   Keep it instead of the first where it takes more of the names learned than the first takes together with the groups it leaves out.
   Count only as many of those groups as an answer shows beside the first: fifteen, or fourteen where the first candidate is kept, since it shows a row of its own; the groups that hold the most names learned count first.
3. The forms that every sibling still has must then hold at least half of the names the candidate may take under each, and at least two of them.
   A sibling that falls short leaves the candidate, and steps 1 to 3 are applied again to the siblings that remain, which must be two or more.
4. Keep the candidate only when more than four forms are left to it, two of its folders or more hold its names, and it repeats more than the groups it replaces.
   It repeats its names less those of its folder that holds the most.
   A replaced group repeats its names there less one for each row. Sum the fifteen groups that repeat the most.

The folders inside a kept candidate's folders are not looked at for others, so no name is in two of them.

Keep at most 12 of these candidates, those that rank first, and only those that would rank among the first 15 rows.
Only those are counted in `candidate_count`. Each counts as one of the 50.
Where more than 50 remain, leave out rows of file names from the end of the ranking, preserving the 12 file-name rows that hold the most bytes. `caps` then has `model_limit`.

The comparisons of siblings in one request are bounded by a budget. Past it, no other candidate is looked for.

### How its files are counted

In step 2, a row of repeated folders accepts a file under one of its folders whose form is one that two of its folders or more were found to share in the names learned, and that no group kept for itself.
The form is what is compared, never the spelling: numbers, dates and identifiers in a name, such as the number in `step-001.txt`, are read as varying parts, while a short folder name such as `ab/` stays as spelled (a row of file names may still read a set of such folders as one varying part), and the folder's own name is taken for a mark where no ASCII letter or digit adjoins it.
So a file whose spelling one folder alone has is accepted when its form was learned in two, and a file whose form was learned in one folder alone stays outside the row.
The row counts every file it accepts.

No row of repeated folders and row of file names in one answer accept one file, and no two rows of repeated folders do.
Two patterns of file names may accept one file, with or without repeated folders.
Count it against the accepting pattern with the fewest free captures, then the most pinned captures, then the fewest folders that may have any name ([Folders alike inside](#folders-alike-inside)), then the fewest captures of identifiers, each of which takes a name's run of letters and digits that is read as an identifier rather than as a number, date or other varying part, of the width it was learned with, then the least JSON encoding of its path, then the least pinned values in capture order, then the least JSON encoding of the whole predicate.
A pattern whose files all go to other patterns has no row.
Where a row of repeated folders accepts one of the names learned that a row of file names beside it accepts too, look for the candidates again without that row of repeated folders.
Where that leaves another such row, the answer has none.
The names learned are held, so nothing is read for this check.
The check is made whatever the budget left, as it compares no siblings.
Where the names learned are every file under the path, no other file can be accepted by both.

### Which answer is given

Wherever there is a row of repeated folders, step 2 counts two answers in the one reading:

- the answer with the rows of repeated folders and the rows of file names beside them;
- the answer of the rows of file names alone, which is the answer where no repeated folders are looked for.

Each has its own rows, its own `outside` and its own totals by folder.
The second is finished only when it may be given. Give the second answer in two cases, and the first otherwise:

- the count finds a file that a row of repeated folders and a row of file names beside it both accept;
- the first answer is `abstained` and the second is not.

The second answer may fail to be made where the rows of file names alone fail, as they do where no repeated folders are looked for.
In the first case the request then fails in the same way. In the second case the first answer is given.

So rows of repeated folders never make an answer `abstained` that the rows of file names alone would show.
A completed answer uses two reads. The choice between the two answers uses the recount and abstention rules, subject to the request limits.

Where the rows' repeats are weighed (`abstained`, the exchange in step 3, `pattern_confirmed`), subtract one file for a row of file names. For a row of repeated folders, subtract the files of the member folder that holds the most.
For `pattern_confirmed`, a repeated-folder row whose members are directly under the requested path contributes zero repeats to each member.

## What a pattern describes

A row says that the files counted in it have names of that form.
It does not say that every combination of its field values exists: `combination_count` says how many do, of the `possible_combination_count`.
Compare those two, and not the files, as a listing may have a name twice.
An inferred pattern is no glob for a shell and no filter: no operation takes one.

## What a field says

Each varying part of a pattern has a field. The operation counts its field details over every file of the row, independently of the sample.
For that varying part, the field details (`PathPatternField`) give

- the kind of text the values are,
- how many different values there are,
- the smallest and the largest,
- where the values form a sequence, whether every number or date between the two was seen, how many were not, and the first five of those,
- the values that the most files have, each with its files,
- whether the part is spelled as an earlier part of the same name in every file.

Every answer has the whole field details of every field of every row: no parameter asks for it, and none leaves it out.
The smallest and the largest alone never say that the values between them were seen.
`range_status` says whether they were, and `missing_count` how many were not.
Neither is given of values that are no sequence, which fill less than four fifths of their range: the numbers of a few runs, weekly dates and working days lack no file.

## A folder the rows say little of

The answer names a folder directly under the path when the bytes of its files outside the rows are a twentieth or more of the bytes under the path.
It names at most five such folders, those with the most uncovered bytes.
For each, the answer gives what it holds, how much the rows hold and how much they do not (`uncovered_branches`).
The rows are no account of those uncovered bytes. Summarize the folder itself to see its patterns.
Where `abstained` is true, a client shows the folders themselves (`immediate_folders`), and one row at most is counted here.

## The folder to look at next

`next_folder` is the folder whose own summary would show patterns that this one does not, the one with the most bytes left out.
Where nearly all that is left out is in one folder, it may be a folder further down.
It is null where no folder has enough of them: they hold at least half of what this answer leaves out of the folder and, where `abstained` is false, that is at least a twentieth of the path.

## No patterns

Where the rows cover too little of the path in files or in bytes, the answer says so (`abstained`).
A client then shows the folders directly under the path and the largest files (`immediate_folders`, `largest_files`), beside a few of the largest rows at most.
Every row is in the answer all the same.

## A large path

A path of a Bucket with no stored answer is counted before it is read.
The count is the record's, as [How much it reads](#how-much-it-reads) says, a count of 0 included.
Without one, it is the objects at or under the path that the inventory's key index places, counted from where their keys lie without reading any object.
Where it is more than 1,000,000, the request is refused with `PATH_PATTERNS_READ_LIMIT` before any object is read: every one of those objects is an entry, more than a read takes.
Its `details` has `path`, the path read, `entries_read` 0, `limit_entries` 1000000, `file_count`, the count, and `reason`:

| `reason` | The path | What stores its patterns |
|---|---|---|
| `not_registered` | A folder that is not registered | An inventory analysis (`analyzeInventory`), which registers it as it registers every folder of at least `register_min_objects` objects; registering it first where an analysis turns that rule off or sets it above the folder's count, or reads a truncated inventory, from which it registers no folder by its objects |
| `not_analyzed` | The root, or a registered folder, whose stored patterns are not those of the inventory in use and the paths registered now | An inventory analysis |
| `prefix_listing` | Any path while an imported listing of one prefix is in use | Nothing: `analyzeInventory` stores none |

`not_registered` and `not_analyzed` name the causes `USAGE_READ_LIMIT` names so; `prefix_listing` is this operation's own.
A client must accept a `reason` it does not know.
Where neither the record nor the key index counts the path, it is read as any path is, under the limits of [How much it reads](#how-much-it-reads).
The count and the read are of one version of the inventory in use.
Where the inventory in use moves to another version between them, the request is decided again at the version in use then, and answers `UNAVAILABLE` if it keeps moving.

With `read_large=true` the path is read whatever its count, with no limit on entries, within the 30 seconds of [How long it reads](#how-long-it-reads).
Where its first read of the objects would leave too little of that time to finish the summary, it stops before an object that remains, having read at least one.
The answer then summarizes the objects read by then, with `read_stopped` (`PathPatterns`, [read_stopped](schemas/PathPatterns.md#read_stopped)).
A stored answer, and a refusal by the record's own count, read no part of the listing.
A read-only server counts a request among its reads of inventories from when it first reads the listing, its key index included (`Server`, [A read-only server](schemas/Server.md#a-read-only-server)).

## How long it reads

The operation bounds a read of the inventory in use at 30 seconds, whoever calls it, from when it first reads the listing.
On a read-only server, the 30 seconds start when the request has its turn among the reads of inventories, so that a wait for it spends none of them; a wait that fails answers `UNAVAILABLE`.
Deciding which path a Bucket path given without its final slash names ([*A Bucket path without its final slash*](wire-rules.md#a-bucket-path-without-its-final-slash)) reads the inventory before the 30 seconds start, and checking after the read that it still names it reads it after the read. A read begun again, for a path decided again, has what is left of the 30 seconds.
Without `max_duration_seconds`, a live listing has no fixed time limit.
If a positive `max_duration_seconds` stops a live listing, return the counted figures with `coverage=truncated` and no `unread_entries_only`.
If the 30-second inventory deadline expires before the answer is ready, return `PATH_PATTERNS_TIME_LIMIT` with no patterns.

| Detail on the inventory time-limit refusal | Value |
|---|---|
| `path` | The path read: a Bucket path given without its final slash may be read with it. |
| `limit_seconds` | 30 |
| `entries_read` | Distinct entries read under the path by the deadline, a lower bound. Count each once across both passes. Include directories, links and additional file names on a Filesystem. |

A caller that gives up first is answered `CANCELED`, as for any operation.

## How much it reads

The operation reads at most 1,000,000 distinct entries under the path, counted as `entries_read` is counted [above](#how-long-it-reads), but with `read_large=true` ([A large path](#a-large-path)).
At the entry after that, before it reads the entries a second time, it answers `PATH_PATTERNS_READ_LIMIT` and no patterns: `details` has `path`, the path read; `entries_read`, the entries it had read, a lower bound of the entries there; and `limit_entries`, 1000000.

If a live listing exceeds 1,000,000 distinct entries under the path, its `PATH_PATTERNS_READ_LIMIT` details also give the `file_count` and `allocated_bytes` counted before the limit.

For an inventory read where the record already counts more than 1,000,000 files under the path, each of them an entry, return `PATH_PATTERNS_READ_LIMIT` before opening the listing.
For this preflight refusal, give `entries_read` of 0 and the recorded `file_count`; for a Bucket, also its `reason` ([A large path](#a-large-path)).
The record counts them at the root of the listing, the storage's root or the prefix of a listing of one prefix (`InventoryResult.file_count`), and at a registered path whose observation was read from the listing as it is now, or written into it by a refresh. In a Bucket it also counts them from the figures an inventory analysis stored from the listing as it is now (`analyzeInventory`).
It counts them so at a registered path, and at a folder that the stored totals of the nearest registered path above it name as one of its child folders.
A narrower folder or prefix holds fewer.
