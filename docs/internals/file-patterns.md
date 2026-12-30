# How Varve finds file patterns

`varve patterns` shows which file names follow a pattern and how many files
and bytes those patterns cover. The core pattern-inference engine is also
published standalone as a Go library and CLI in
[Pathshape](https://github.com/varveio/pathshape).

## Try it on a folder of runs

In `work:runs`, put six 11-byte files at `raw/run-01.bin` through
`raw/run-06.bin` and six more at `logs/run-01.log` through
`logs/run-06.log`. Add a 7-byte `README.md`, then give it a second name
by making `raw/run-07.bin` a hard link to it. Take an inventory of
`work` with `varve inventory create work`.

Run `varve patterns work:runs -o json`. The two rows,
`raw/run-{1}.bin` and `logs/run-{1}.log`, together cover 12 files and
132 bytes. `README.md` sorts before its second name, so it counts once
under `outside` with 7 bytes. The whole folder (`subtree`) has 13 files
and 139 bytes.

Run `varve patterns work:runs/raw/ -o json`. This request chooses names
again within `raw/`. Here the README's only name is `run-07.bin`, and
the row covers all seven files and 73 bytes. Nothing is outside the row.

[acceptance/scenarios/patterns.txtar](../../acceptance/scenarios/patterns.txtar)
checks these figures using the fixture's local paths `lab/data/runs`
and `lab/data/runs/raw`.

## The two passes

Both passes read one listing. A live Filesystem request first writes a
[temporary listing](../../internal/listingread/temporary_inventory.go) of the held folder.
[Patterns operation](../../api/v1/spec/api/getPathPatterns.md) ·
[PathPatterns](../../api/v1/spec/api/schemas/PathPatterns.md) ·
[FilesystemPatterns](../../internal/listingread/filesystem_path_summary.go) ·
[TestFilesystemPathPatterns](../../internal/listingread/filesystem_path_summary_test.go)

```text
Selected or temporary listing → requested folder, in listing key order
Pass 1 → count files and lengths, sample relative names, fix candidate layouts
Pass 2 → read the folder again, count files, lengths and fields for the layouts
       → keep the chosen rows, count the remaining files in outside
```

## Which files reach both passes?

Each pass strips the folder prefix and counts only regular files. For a
file with several names, the first key in byte order within the folder
gets the count, using the device and inode pair. A narrower folder
chooses its own first name. That name is the one used for sampling,
counts, field values and examples.
[compute and claim](../../internal/listingread/filesystem_path_summary.go) ·
[TestFilesystemPathPatterns, first name and exact partition](../../internal/listingread/filesystem_path_summary_test.go)

A single-name file needs neither number. An unread entry, a missing or
zero link count, or an incomplete pair for a file with several names
leaves a gap. When the listing stops at mounts, the walk
also skips folders whose device is unknown or differs from the inventory
root's device. It skips their descendants too, even when the requested
folder is inside one.
[compute and claim](../../internal/listingread/filesystem_path_summary.go) ·
[PathPatterns](../../internal/explore/path_summary.go) ·
[TestFilesystemPathPatterns, runs scope cases](../../internal/listingread/filesystem_path_summary_test.go)

## How the rows are made

Pattern discovery, recounting, field profiling, row ranking, and table rendering
are implemented by the [`github.com/varveio/pathshape`](https://github.com/varveio/pathshape)
library (see [pathshape architecture](https://github.com/varveio/pathshape/blob/main/docs/architecture.md)
and [rules format](https://github.com/varveio/pathshape/blob/main/docs/rules-format.md)).

Pass 1 samples eligible names to find repeating patterns. The sample can change
which patterns are found. Pass 2 uses the fixed candidates and credits each file
to at most one row. Field profiles and examples come from this count over the
whole folder. Files from dropped rows go to `outside`, so `covered + outside`
reconciles with `subtree` in file count and known length.

A measure sums known file lengths. Its size is null when it contains files
and none has a known length. A Filesystem summary reports known space on disk
in `allocated_bytes` for measures and file examples.
[filePatternMeasure and patternFiles](../../internal/server/summary.go) ·
[TestFilesystemPathPatterns, unknown length and first name and exact partition](../../internal/listingread/filesystem_path_summary_test.go)

## Limits

- Discovery uses up to 65,536 eligible names (`pathshape.InferenceSampleK`). Above
  that cap, up to 32 places go to the largest files, and deterministic priority
  fills the rest. The second pass counts up to 50 candidates and keeps up to 15
  groups (`pathshape.TemplateMaxRows`). Numeric field ranges use bounded bitmaps
  (up to 1,024 chunks of 4,096 numbers) so results stay identical across parallel
  counting lanes; see [pathshape architecture](https://github.com/varveio/pathshape/blob/main/docs/architecture.md#algorithmic-properties).
- `truncated` coverage means the inventory had gaps or the folder read
  left out entries for the reasons above. The counts and sizes describe
  what the summary could include.
  [compute and claim](../../internal/listingread/filesystem_path_summary.go) ·
  [PathPatterns](../../internal/explore/path_summary.go) ·
  [TestFilesystemPathPatterns, runs scope cases](../../internal/listingread/filesystem_path_summary_test.go)
- An inventory-source request with no inventory in use gives `INVENTORY_REQUIRED` (`no_inventory`). A
  listing that cannot be read as recorded gives `INVENTORY_NOT_USABLE`
  (`unreadable`).
  [PathPatterns](../../internal/explore/path_summary.go) ·
  [TestInventoryPathPatterns](../../internal/server/summary_external_test.go) ·
  [TestPathPatternsAnswersARefusedListingAsUnreadable](../../internal/explore/path_summary_test.go)
- The read remembers up to 1,000,000 distinct files with several names
  (`maxLinkedFiles`). The next one gives `INVENTORY_NOT_USABLE`
  (`multi_name_limit`).
  [maxLinkedFiles](../../internal/listingread/filesystem_inventory_measure.go) ·
  [FilesystemPatterns and claim](../../internal/listingread/filesystem_path_summary.go) ·
  [TestFilesystemPathPatterns, identity cap](../../internal/listingread/filesystem_path_summary_test.go)
- A path of a Bucket with no stored patterns is read on request only up to
  `storage.ScanFileLimit` objects, counted by the record or else by the
  listing's key index (`BucketFiles`) without reading them; one whose
  count neither knows is read under the summary's own limits. Above it,
  the answer is `PATH_PATTERNS_READ_LIMIT` with a reason. `read_large`
  reads it anyway with no entry limit (`LargeBucketPatterns`): a first pass
  past a sixth of the time left stops before an entry that remains, and
  the recount reads the same first keys (`patternScan`), so the answer
  says `read_stopped`. The count and the read are of one version; a move
  between them decides the summary again, once. A read-only server's
  turn among inventory reads, and the 30 seconds, begin when the listing
  is first read, its key index included (`PatternsRequest.Begin`).
  [PathPatterns and patternsFileLimit](../../internal/explore/path_summary.go) ·
  [LargeBucketPatterns and BucketFiles](../../internal/listingread/path_summary.go) ·
  [TestPathPatternsOfALargePath](../../internal/explore/path_summary_test.go) ·
  [TestLargePathsAreNotReadOnRequest](../../internal/service/figures_patterns_test.go) ·
  [TestSummaryOfALargeFolder](../../internal/server/summary_test.go)
- The inventory read's 30-second deadline (`patternsLimit`) gives `PATH_PATTERNS_TIME_LIMIT`
  instead of a summary. Its `entries_read` is a lower bound on the number
  of entries in the folder. It counts distinct entries read, including
  directories, links and extra names, once across the two passes. A caller
  that cancels first gets `CANCELED`.
  [compute](../../internal/listingread/filesystem_path_summary.go) ·
  [patternsLimit, GetPathPatterns and patternsTimedOut](../../internal/server/summary.go) ·
  [TestSummaryTimeLimit](../../internal/server/summary_test.go)

## Layouts from one read

The two passes are three `pathshape` pieces: a `Sampler` per scope, `Learn` and a
count. Samplers of disjoint files merge exactly, so one read can feed a
`Sampler` per registered path and fold each into the paths above it.

`Rules.Summarize` then answers from memory. A scope whose files all fit
in its `Sampler` is counted, as the second pass would count it. A larger
scope gets an estimate labeled `sample_estimate`: rows of file names
only, each with its estimated share of files, and no bytes or field
profiles.

Rules also encode as versioned JSON (`pathshape.RulesFormat` and
`pathshape.AlgorithmVersion`). Rules of another format or algorithm, or
malformed predicates, are refused when loaded and learned again; a stored
summary keeps the algorithm name it was made with via
[EncodeStoredPatterns and DecodeStoredPatterns](../../internal/storage/stored_patterns.go),
and answers as it was stored, marked `outdated_algorithm` where that name is
not this release's (`PatternsOutdated`), until an analysis replaces it. Its
files, sizes and patterns were counted and stand. Its gaps and combinations
may have meant something else, so the answer leaves them out
(`Summary.ClaimsOmitted`) and the table says so.
Loaded rules count a later listing exactly with `Rules.Recount` on one lane,
or `Rules.Count` on several, whose lanes merge into the same summary.
[Stored pattern tests](../../internal/storage/stored_patterns_test.go)

The table is printed by `pathshape.WriteTable` from the answer of the API,
which `tableSummary` turns back into a `Summary` with the version that made it
(`pathshape.RestoreSummary`). A member of `Summary` that the table reads must
therefore be in the stored form and in `PathPatterns` too.
[tableSummary](../../internal/cli/summary.go) ·
[TestSummaryHTTPToCLIParity](../../internal/cli/summary_test.go)

`inventory analyze` uses these pieces to store every registered path's
layouts, which `patterns` answers from with no read; see
[the record](record.md#stored-totals). A stored estimate answers only a
path of more than `storage.ScanFileLimit` objects: a smaller one is read
on request, so a count never makes its summary less exact. The estimate
answers it only where that read is refused: by a read-only server over
an inventory in an object store, or for a listing that cannot be read.
Counting against rules covers the root, each folder with nothing
registered below it and each folder above that limit.
[PathPatterns and listingRefused](../../internal/explore/path_summary.go) ·
[patternCountable](../../internal/storage/figures_patterns.go) ·
[TestCountLeavesSmallPathsExact](../../internal/service/figures_patterns_test.go) ·
[TestPathPatternsReadsASmallPathOverItsEstimate](../../internal/explore/path_summary_test.go)

A build sizes each path's sample so that the samples of every path hold
at most about `patternBudget`, 4,000,000 names: about 0.8 GB at about 100
bytes a name with its key. A path's limit (`patternLimit`) is that budget
shared among the paths, the root included, kept between 256
(`patternLimitLeast`) and 4,096 (`patternLimitMost`); the answer reports it
as `sample_limit`. Past 15,625 paths each sample holds 256 names and the
budget gives way: 20,000 paths hold 5,120,000 names. Each sample also
keeps up to 32 of its largest files, up to 640,000 more names for 20,000
paths. A registration and a refresh of a folder sample with the limit the
registered paths set then, as a count would.
[patternBudget and patternLimit](../../internal/storage/figures_patterns.go) ·
[TestPatternSamplesStayWithinTheBudget](../../internal/storage/figures_patterns_test.go)

With `pattern_counts` `known`, `patternRead.settle` chooses between the
count against stored rules and the rules learned from the sample now. It
measures both on the path's sample (`Rules.Coverage`), repeated folders
included, as an estimate's shares are made. The new rules replace the
stored ones only when they hold more of the sampled files by more than
`coverageMargin`: three standard errors of a share near a half,
`3 * 0.5 / sqrt(n)` for `n` uniform names, and never less than
`patternCoverageGain`, 0.02. That is 0.094 with 256 names and 0.023 with
4,096. The count is still shown, unless the rows the estimate shows
hold more than the count's rows matched by the same margin: the
estimate is then shown.
[settle and coverageMargin](../../internal/storage/figures_patterns.go) ·
[TestStoredRulesAtSmallSamples](../../internal/storage/figures_patterns_test.go)

A count against rules bounds the evidence of a numeric field by the
objects of the listing it reads, not by those the rules were learned
from, so that counting the same files gives the same answer on any
ranges and as a read of the inventory does.

## Not built

A listing of names alone gives `NOT_IMPLEMENTED`.
[FilesystemPatterns](../../internal/listingread/filesystem_path_summary.go) ·
[TestFilesystemPathPatterns, names alone](../../internal/listingread/filesystem_path_summary_test.go)

Support for names-only listings, using the page index to prove a folder has
no files with several names, and faster reads for very large folders are
not built yet.

## Not checked

Discovery does not prove it found every family of names. The lengths
come from the inventory listing and are unchecked against the files
on disk now.
[compute](../../internal/listingread/filesystem_path_summary.go) ·
[TestFilesystemPathPatterns, unknown length](../../internal/listingread/filesystem_path_summary_test.go)
