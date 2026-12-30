# Pattern totals and folders

The patterns view accounts for groups and the files outside them. The folders view reports how much the patterns cover, shows at most three of the largest patterns, then shows folders.

## Account for groups and files outside the patterns

After the pattern rows, if groups were not selected, print `+ N smaller patterns · M files · SIZE · --full shows them`.
N counts the unselected groups, with `1 smaller pattern` for one. M and SIZE sum their figures.
On this line, insert ` · more past the limit of 15` before ` · --full shows them` when `caps` has `model_limit` and the answer has 15 groups.
Every group counts on its own line or on the smaller-patterns line.
With `--full`, print each on its own.

Then print `Outside all G patterns: N files · SIZE`. G counts every group in the answer, including those on the smaller-patterns line.
For one group, print `Outside the pattern: N files · SIZE`.
N and SIZE come from `outside`. It holds the files of no row, including files of families left out by the limit of 15 groups.
When `outside_unnamed_count` is N above 0, append ` · N empty, invalid or folder-marker names`. Use `name` for one.
When `outside_skipped_count` is N above 0, append ` · N names not compared (over 1,024 bytes, over 31 folders deep, or not a file name)`, again with `name` for one.

In the ordinary patterns report, name folders on the outside line only when they fit.
When `abstained` is false, append ` · largest share in ` and the folders of `uncovered_branches` with more than one file, as many as the width leaves room for, if any.
Print each such folder in the answer's order. Print its name, a `/`, a space and its `unexplained_bytes` as a size in round brackets.
Join them with `, ` (`  Outside the pattern: 3 files · 210 B · largest share in pair/ (110 B)`).
A folder of one file is not named: one file repeats nothing, so it has no pattern to explore.
No folder is named when `abstained` is true: the branches of an abstained answer are measured against one family at most, not against the patterns the line counts.

## Add outside details in the full patterns report

In the full patterns report (`--full`), print every group whole and cut no line. Also print the figures the report leaves out to fit.
The full report names no folder on the outside line.
When `caps` has `model_limit` and the answer has 15 groups, end that line with ` · more past the limit of 15`.

After the outside line, print `Outside, e.g. ` and the entries of `outside_examples`. Where there are more than eight, print the first seven and the largest of the others, breaking ties by name.
Print each as `PATH (SIZE)`, using `[path omitted]` for a null path. Join the examples with `, `.

Then print one line for each folder of `uncovered_branches` with more than one file. Print `NAME/ · N files · SIZE`, with N and SIZE from its `subtree`.
On these lines, X is the folder's `unexplained_bytes`. P is the share of its size accounted for by the size of its `covered`.

| Full patterns report, uncovered folder with more than one file | Text after the folder figures |
|---|---|
| `abstained` is false | ` · X outside the patterns · P of its bytes in them` |
| `abstained` is true and the answer counts one row for the folders ([`PathPatternBranch`](../../../openapi/components/schemas/PathPatternBranch.yaml)) | ` · X outside the largest pattern · P of its bytes in it` |
| `abstained` is true and no family is shown | The line ends with ` · X unexplained · P covered` |

## Report other entries and a dominant file in the patterns view

For a Filesystem, print `Folders and other entries: SIZE on disk` when its `other_entries` has `allocated_bytes` or `unmeasured_entries` above 0.
Take SIZE from `other_entries`. This line follows the outside line and any lines that `--full` adds to it.

Next, print `One file is P of the bytes: PATH (SIZE)` when all of the following hold.

- `coverage` is not `truncated`.
- `subtree.size_bytes` is known.
- `subtree.unsized_files` is 0.
- The first of `largest_files` has a known size greater than the rest of `subtree.size_bytes`.

P is the share its bytes are of `subtree.size_bytes`. PATH is its path, or `[path omitted]` for a null path. SIZE is its size.

## Add descriptors and folders in the full patterns report

The descriptor line follows `One file is P of the bytes` where that line prints. Show the descriptor line when `descriptors.file_count` is above 0 and `descriptor_files` has a file.
Print `README, LICENSE and similar files, in the patterns or outside them · N files · SIZE`, taking the figures from `descriptors`.
Append ` · e.g. ` and the `nearest` of each of the first five of `descriptor_files` that have one, joined with `, `.

When `abstained` is true, the report prints `Largest repeated family (P of scope): PATTERN` if the answer counts one row for the folders ([`PathPatternBranch`](../../../openapi/components/schemas/PathPatternBranch.yaml)).
P is that row's share of `subtree.size_bytes`, and PATTERN is its full displayed pattern.
For an abstained answer, the full patterns report then shows the folders as the folders view prints them. Show every folder of `immediate_folders` and no line of smaller folders.
In that folder listing, print the largest files last.

## Finish the patterns view

Print the [`Key:` line](patterns-rows.md#explain-the-notation).
Then, where the answer has a `next_folder`, print `Next: ` and [the command for it](patterns-details.md#build-the-command-for-a-folder).
In the full report, both follow its extra details.
The full report (`--full`) prints every figure in the answer that the report without it prints or counts, and `--values` the fields of every row.

## Open the folders view

First print `N patterns hold P of the files · Q of the bytes` (with `1 pattern holds` for one).
Append `, too few to sum it up`.
N counts the groups of rows.
P and Q are the shares of `subtree` that `covered` is; when `subtree` has more unsized files than `covered`, print `(SIZE of known bytes; N unsized files)` in place of ` · Q of the bytes`, SIZE the known size of `covered`.
A line wider than the terminal continues on the next at a word, after the same two spaces.
When `covered.file_count` is 0, print `No pattern repeats here.` instead.

## Print the largest patterns above the folders

Where `covered.file_count` is above 0, print the three largest groups next, or every group where there are fewer.
A group needs no 1% of the files or bytes to be one of them.
Print them as the patterns view does: the column heads, each group's line and endings, the example under the first and, with `--values`, the field lines ([*Print the pattern rows*](patterns-rows.md#print-the-pattern-rows)).

For the other groups, print `+ N smaller patterns · M files · SIZE · --full shows them`, with `1 smaller pattern` for one.
Print the [`Key:` line](patterns-rows.md#explain-the-notation) last.

Where `outside_skipped_count` is N above 0, then print `N names not compared (over 1,024 bytes, over 31 folders deep, or not a file name).`, with `name` for one.

## Select folders without the folder limit

Take the folders of `immediate_folders` from largest to smallest by `subtree.size_bytes`, breaking ties by name.
In the ordinary report, show the first 16 that hold at least 1% of the files or of the bytes of `subtree`.

## Print the folder rows

Without the folder limit, use the pattern column heads with `FOLDER` in place of `PATTERN`.
Print one line per folder, with the two cells as for a group, then its name and a `/`.
When its `pattern_confirmed` is true, append `  · has a pattern` (`         64   145.3 GiB  20110521/  · has a pattern`).
A folder whose `pattern_confirmed` is false has no mark.

## Account for files without the folder limit

Print `+ N smaller folders · M files · SIZE` for folders not printed, using `1 smaller folder` for one.
For files in no folder, print `N files directly in this folder · SIZE`.
When every file is direct, use `All N files are directly in this folder, in no folder under it.` instead.
For one file in that case, use `The only file is directly in this folder, in no folder under it.`.

## Show folders when the answer has the folder limit

When `caps` has `folder_limit`, `immediate_folders` has 32 of the folders directly under the path: the first 32 by name in a read, and in a stored answer counted from a sample that holds every file; 32 of the 256 largest in a stored answer counted exactly (`PathPatterns`, `folder_limit`).

| Report with the folder limit | Folders to print | Column head |
|---|---|---|
| The folders view | Every folder of `uncovered_branches`, from largest to smallest by `subtree.size_bytes` | `FOLDER (each holds 5% of the bytes or more)` |
| The folders of the full report (`--full`) | All the folders of `immediate_folders` | `FOLDER (32 of more than 32)` |

In either case, the answer names too few folders for the smaller-folders line: print instead `+ other folders · M files · SIZE` for what `subtree` holds beyond the printed folders and `direct`, then the direct-files line as without the folder limit, so that the table adds up to `subtree`, and then `More than 32 folders here. To list them by size: ` and the command of `varve du`.
Leave out the `+ other folders` and direct-files lines where `subtree` or `direct` has files of unknown size, or the listing is incomplete or truncated, whose lower bounds give no difference.

On a Filesystem with nonzero space in `other_entries`, label this remainder
`+ other folders and entries`. It can include the current folder's own blocks.
Show a remainder with positive size even if its file count is zero.

When `caps` includes `folder_overlap`, print `Some counts may overlap. The total counts each entry once.`
after the folder rows, where any is printed. With the folder limit, omit the remainder and direct-files
lines. Without the limit, keep the number of smaller folders but omit their
combined file count and size.

## Finish the folders view

Then print `Largest files: `, or `Largest file: ` where the answer has one, and the first of `largest_files` as `PATH (SIZE)`, using `[path omitted]` for a null path.
Append `, ` and the second file in the same form where the width leaves room.

Where the answer has a `next_folder`, print `Next: ` and [the command for it](patterns-details.md#build-the-command-for-a-folder).

## Show outside examples and descriptor files

With `--outside` on a counted `table` report, print every entry of `outside_examples` (up to 32 files) and `descriptor_files` (up to 8 names) after the report — after `Next:`, when present — at full width and in the answer's order, using the [hostile names rule](../output-names.md#hostile-names).

When `outside_examples` is not empty, print `  Outside examples:` followed by `    PATH (SIZE)` for each file, using `[path omitted]` for a null path and `unknown` for a null size.

When `descriptor_files` is not empty, print `  README, LICENSE and similar files, in the patterns or outside them:` followed by `    NAME · N files · SIZE · nearest PATH` for each descriptor, using `1 file` for one, `unknown` for a null size, and `[path omitted]` for a null `nearest`.
When the report is a lower bound, mark the count and any known size as lines ([Print figures for a truncated listing](patterns-inventory.md#print-figures-for-a-truncated-listing)).

Omit a section when its list is empty. An `estimate` prints neither section.
