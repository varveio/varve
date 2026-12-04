# FilePatternSummary: rules

Every path, template and name in it is relative to `path`: the
answer's `path` followed by one of them is a path inside the
storage, and for the root the two are the same. A folder of a
Filesystem has no `/` at its end, and one stands between the
two: `runs` and `raw/a.bin` are `runs/raw/a.bin`.

Every `Measure` here is added up over all the files the
inventory lists under the path, and `covered` and `outside`
add up to `subtree`, `unsized_files` included; on a Filesystem
`other_entries` with them adds up to it in `allocated_bytes`
and `unmeasured_entries` too. A file with several names is
counted as `getFilePatterns` says (*A folder of a
Filesystem* in spec/api/getFilePatterns.md). Where the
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
| `ambiguous_title` | Two layouts or more would have been written as one template and could not be joined; at most one of them went on to the choice of the rows, and the others are no row |
| `depth_limit` | A name has more than 32 components and took no part in the rows |
| `field_limit` | A layout has more varying parts than a row carries, which is 16, and is no row |
| `folder_limit` | The path has more folders directly under it than `immediate_folders` keeps track of, which is 32 |
| `key_length` | A name is longer than 1,024 bytes; it took no part in the rows and is no example |
| `model_limit` | More layouts were found than the 50 that are counted over every file, or more groups of them than the 15 an answer gives |
| `sample_limit` | More than 65,536 names could take part; the rows were learned from a sample of 65,536 |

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
`immediate_folders`, which keeps track of 32. A client
that shows one says that a summary of that folder alone
shows its layout.

## Related rules

- [A folder of a Filesystem](../getFilePatterns.md#a-folder-of-a-filesystem)
