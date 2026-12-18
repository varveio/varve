# PathPatterns: rules

Every path, pattern and name in it is relative to `path`: the
answer's `path` followed by one of them is a path inside the
storage, and for the root the two are the same. A folder of a
Filesystem has no `/` at its end, and one stands between the
two: `runs` and `raw/a.bin` are `runs/raw/a.bin`.

Every `Measure` here is added up over all the files the
inventory lists under the path, and `covered` and `outside`
add up to `subtree`, `unsized_files` included; on a Filesystem
`other_entries` with them adds up to it in `allocated_bytes`
and `unmeasured_entries` too. A file with several names is
counted as `getPathPatterns` says (*A folder of a
Filesystem* in spec/api/getPathPatterns.md). Where the
inventory records no length for a file, each `Measure` that
counts the file leaves it out of `size_bytes` and counts it in
`unsized_files`, as every `Measure` does, and likewise for its
space on disk with `allocated_bytes` and `unmeasured_entries`.
Where the inventory left something out, `coverage` is
`truncated` and every `Measure` here is a lower bound.

**Which size.** The bytes of a summary are its size: on a
Bucket the length, `size_bytes`, and `allocated_bytes` is
null; on a Filesystem the space on disk, `allocated_bytes`,
with the length beside it in `size_bytes`. `subtree`, `direct`
and the `subtree` of a folder are the figures `getUsage` gives
for that path (`PathUsage.subtree`, `PathUsage.direct`,
`UsageChild.subtree`): on a Filesystem the `allocated_bytes` and
`unmeasured_entries` of a `subtree` also hold the own blocks of
the folders, symbolic links and other entries under it, the
path's own folder among them, which `other_entries` holds
alone. `direct`, the rows, `covered`, `outside`, the
descriptors and the files count files alone. Wherever this answer's
descriptions name the bytes, or `size_bytes` as a figure that
is compared, ranked or shared, on a Filesystem they mean
`allocated_bytes`, and `unmeasured_entries` where they mean
the files that `size_bytes` leaves out: the sample's largest
files, the choice of the rows, `abstained`, the shares of
`covered`, the order of `immediate_folders`, `outside_examples`
and `largest_files`, and `uncovered_branches` with its
`covered` and `unexplained_bytes`. No choice of a
Filesystem's summary reads a length.

## caps

A limit never drops a file
from a total: what it keeps out of the rows is counted in
`outside`. A client must accept a name it does not know.

| Name | What it says |
|---|---|
| `ambiguous_title` | Two patterns or more would have been written as one pattern and could not be joined; at most one of them went on to the choice of the rows, and the others are no row |
| `depth_limit` | A name has more than 32 components and took no part in the rows |
| `field_limit` | A pattern has more varying parts than a row carries, which is 16, and is no row |
| `folder_limit` | The path has more than 32 folders directly under it, and `immediate_folders` names 32 of them: the first 32 by name in a read, and in a stored answer counted from a sample that holds every file; 32 of the 256 largest in a stored answer counted exactly (`analyzeInventory`, *Stored patterns*). The rows count every file. A stored answer of a path with more than 4,096 such folders also names only branches among the first 4,096 by name (`uncovered_branches`), the folders whose files a count keeps for each row |
| `folder_overlap` | The immediate folder counts and direct files can count the same file more than once. This includes a file linked across folders and a sole folder object also counted as direct in a capped report. Subtracting these counts from the parent cannot establish a remainder. |
| `key_length` | A name is longer than 1,024 bytes; it took no part in the rows and is no example |
| `model_limit` | More patterns were found than the 50 that are counted over every file, or more groups of them than the 15 an answer gives |
| `sample_limit` | More names could take part than the sample held: 65,536 in a read, and in a stored answer the analysis's `sample_limit` and up to 32 large files (`analyzeInventory`, *Stored patterns*); the rows were learned from the sample |

## uncovered_branches

The one with the most such bytes
is first, and of two with as many the one whose name
sorts first; at most five are given. Where `abstained` is
true, one row at most is counted: where
`covered.size_bytes` is at least half of
`subtree.size_bytes`, the half rounded up, the row of
more than one file and of a known size above 0 whose
`matched.size_bytes` is the largest, and otherwise none.
Empty when there is none and when `subtree.size_bytes` is
null or 0. A folder may be here and not among
`immediate_folders`, which names 32 at most. A client
that shows one says that a summary of that folder alone
shows its pattern.

## estimate

A stored answer of the root or of a registered path of a Bucket
(`analyzeInventory`, *Stored patterns*) is an estimate where the analysis's
sample of the names under the path did not hold every file and no
exact count replaced it. It is given only for a path of more
than 1,000,000 objects, or for a path of fewer whose listing cannot be
read: a path of fewer is otherwise read and counted (`getPathPatterns`,
*What is read*). Its rows were learned from the
sample, are rows of file names alone and never a repeated folder,
and each gives `estimated_file_share`.

The largest eligible files (`largest_file_count`) take part in discovery
and count once each. Break ties in size independently of the uniform
sample order so ties cannot take the first names from that sample.
Remove those largest files from the uniform sample.
Split the remaining `uniform_sample_size` names in hash order. Use the first
half, rounded down, for discovery and ranking. Reserve the rest for measurement.
When the uniform sample already holds every eligible name, use all of them
and count them directly.

Credit a row with each of its discovery files once, including the largest
files. For the remaining eligible files, multiply their number by the
fraction of the measurement sample that matches the row. Divide the sum
by `subtree.file_count`. The measurement names have no say in which rows
win. The displayed shares add up to `covered_file_share`, at most 1.
A rare pattern may be missed or may have no hits among the measurement
names. Its discovery files alone then contribute to its estimated share.
No share of bytes is estimated: on files of very different sizes a sample
cannot tell bytes apart.

An estimate counts nothing that a sample cannot prove. Each row's
`matched`, and `covered`, `outside` and `descriptors`, have a null
`file_count` and `size_bytes`; a field has its `placeholder`, `name`
and `type`, and no extremes, values, distinct count, range status or
`same_as_field`; a placeholder stands wherever the pattern does not fix
the value, though the sample saw one alone; and the rows are grouped
on what they show. `immediate_folders`, `outside_examples`,
`descriptor_files` and `uncovered_branches` are empty. `subtree`,
`direct`, `largest_files` and `outside_unnamed_count` are counted,
over every file the analysis read, the name of a file as the listing
spells its key. `abstained` is null: whether the rows describe the
path weighs bytes, which an estimate does not, and files alone can
mislead, as a pattern of many small logs holding few of the bytes
would. `algorithm_version` names the estimate.

## read_stopped

A read asked for with `read_large` (`getPathPatterns`, *A large
path*) reads the objects under the path twice, the second time to
count them against the rows learned the first time. Where the first
read has not ended once a sixth of the time left to the read is
spent, it stops before an object that remains, having read at least
one, and the second read counts the objects read again and reads no
other. The answer then
summarizes those objects alone, the first under the path in the
order of their keys, and they may not be like the others: every
`Measure` is a lower bound, `coverage` is `truncated` and has no
`unread_entries_only`, and `read_stopped` says that the read stopped,
with the objects the record or the inventory's key index counts under
the path. A read that has not answered when the time ends is
`PATH_PATTERNS_TIME_LIMIT`, as any read is.

## Related rules

- [A folder of a Filesystem](../getPathPatterns.md#a-folder-of-a-filesystem)
