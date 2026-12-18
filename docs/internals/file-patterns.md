# How Varve summarizes file patterns

`varve summary` shows which file names follow a pattern and how many files
and bytes those patterns cover.

## Try it on a folder of runs

In `work:runs`, put six 11-byte files at `raw/run-01.bin` through
`raw/run-06.bin` and six more at `logs/run-01.log` through
`logs/run-06.log`. Add a 7-byte `README.md`, then give it a second name
by making `raw/run-07.bin` a hard link to it. Take an inventory of
`work` with `varve inventory create work`.

Run `varve summary work:runs -o json`. The two rows,
`raw/run-{1}.bin` and `logs/run-{1}.log`, together cover 12 files and
132 bytes. `README.md` sorts before its second name, so it counts once
under `outside` with 7 bytes. The whole folder (`subtree`) has 13 files
and 139 bytes.

Run `varve summary work:runs/raw/ -o json`. This request chooses names
again within `raw/`. Here the README's only name is `run-07.bin`, and
the row covers all seven files and 73 bytes. Nothing is outside the row.

[acceptance/scenarios/summary.txtar](../../acceptance/scenarios/summary.txtar)
checks these figures using the fixture's local paths `lab/data/runs`
and `lab/data/runs/raw`.

## The two passes

Both passes read one listing. A live Filesystem request first writes a
[temporary listing](../../internal/service/temporary_inventory.go) of the held folder.
[Summary operation](../../api/v1/spec/api/getPathPatterns.md) ·
[PathPatterns](../../api/v1/spec/api/schemas/PathPatterns.md) ·
[FilesystemPatterns](../../internal/service/filesystem_path_summary.go) ·
[TestFilesystemPathPatterns](../../internal/service/filesystem_path_summary_test.go)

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
[compute and claim](../../internal/service/filesystem_path_summary.go) ·
[TestFilesystemPathPatterns, first name and exact partition](../../internal/service/filesystem_path_summary_test.go)

A single-name file needs neither number. An unread entry, a missing or
zero link count, or an incomplete pair for a file with several names
leaves a gap. When the listing stops at mounts, the walk
also skips folders whose device is unknown or differs from the inventory
root's device. It skips their descendants too, even when the requested
folder is inside one.
[compute and claim](../../internal/service/filesystem_path_summary.go) ·
[PathPatterns](../../internal/storage/path_summary.go) ·
[TestFilesystemPathPatterns, runs scope cases](../../internal/service/filesystem_path_summary_test.go)

## How the rows are made

Pass 1 samples eligible names to find repeating patterns. The sample
can change which patterns are found.
[Sampler and Sampler.training](../../internal/pathsummary/sample.go) ·
[Learn](../../internal/pathsummary/learn.go) ·
[TestHeavyFileSurvivesUniformCutoff](../../internal/pathsummary/pattern_discovery_test.go)

Pass 2 uses the fixed candidates and credits each file to at most
one row. Field profiles and examples come from this count over the
whole folder.
[discoverSample](../../internal/pathsummary/discover.go) ·
[Rules.recount](../../internal/pathsummary/learn.go) ·
[dirCache.record](../../internal/pathsummary/recount.go) ·
[TestDiscoveryBackfillsAfterTitleCollisions](../../internal/pathsummary/discover_test.go) ·
[TestFilesystemPathPatterns, first name and exact partition](../../internal/service/filesystem_path_summary_test.go)

Files from dropped rows go to `outside`.
The rows add up to `covered`. Adding `outside` gives `subtree` in
file count and known length.
[publishRows](../../internal/pathsummary/scanner.go) ·
[TestCappedFamilyIsCountedOutside](../../internal/pathsummary/display_test.go)

A measure sums known file lengths. Its size is null when it contains files
and none has a known length. A Filesystem summary reports known space on disk
in `allocated_bytes` for measures and file examples.
[compute](../../internal/pathsummary/scanner.go) ·
[filePatternMeasure and patternFiles](../../internal/server/summary.go) ·
[TestFilesystemPathPatterns, unknown length and first name and exact partition](../../internal/service/filesystem_path_summary_test.go)

## When a sample changes the answer

Discovery chooses the patterns. Counting checks which files match them.
A direct read of 100,000 eligible files learns patterns from 65,536
names and checks all 100,000 files. It can miss a rare pattern and still
count the files of each pattern it found exactly.

An [inventory analysis](../../internal/storage/figures_patterns.go)
keeps 256 to 4,096 names per path and up to 32 large files.
When all files fit, it learns from every eligible name and counts every
file. With `--pattern-counts fresh`, larger paths that qualify for a
count use the full discovery budget and a second read.
With `known`, a count checks the files against previously stored rules.

Only an [estimate](../../internal/pathsummary/estimate.go) needs to infer
how often a pattern occurs in files it has never checked.
A row can win a place in the report because it happened to occur often
in the sample. Using those hits again to predict unseen files would
favor the winners. Varve reserves half the random names for measurement
when the sample cannot hold every eligible name. Discovery hits and the
largest files each count once. Only measurement hits stand for unseen
files. Small samples can still miss rare patterns.

[Stored patterns](../../api/v1/spec/api/analyzeInventory.md) ·
[TestPatternCountsAcrossAnalyses](../../internal/storage/figures_patterns_test.go) ·
[TestEstimateDoesNotExpandDiscoveryHits](../../internal/pathsummary/holdout_test.go)

## Limits

- Discovery uses up to 65,536 eligible names (`InferenceSampleK`). Above
  that cap, up to 32 places go to the largest files (`heavySlots`), and
  deterministic priority fills the rest. A name picked both ways takes
  one place.
  [InferenceSampleK](../../internal/pathsummary/summary.go) ·
  [heavySlots and Sampler.training](../../internal/pathsummary/sample.go) ·
  [TestHeavyFileSurvivesUniformCutoff](../../internal/pathsummary/pattern_discovery_test.go)
- The second pass counts up to 50 candidates (`FrozenRouteLimit`) and
  the answer keeps up to 15 groups (`TemplateMaxRows`).
  [FrozenRouteLimit and TemplateMaxRows](../../internal/pathsummary/summary.go) ·
  [discoverSample](../../internal/pathsummary/discover.go) ·
  [publishRows](../../internal/pathsummary/scanner.go) ·
  [TestDiscoveryBackfillsAfterTitleCollisions](../../internal/pathsummary/discover_test.go) ·
  [TestCappedFamilyIsCountedOutside](../../internal/pathsummary/display_test.go)
- A field of whole numbers keeps a bit for each number it has, in up to
  1,024 chunks of 4,096 numbers (`rangeChunks`). A chunk measures about
  550 bytes, so a field holds at most about 560 KB however many files are
  counted, and checks a range of up to 4,194,304 numbers. A count has a
  field for each numeric part of each row, at most 50 rows of 16 parts,
  or about 450 MB at most. A field reaches its bound only with numbers
  in 1,024 chunks, from at least 1,024 files. Past it, the range is
  `unchecked`, unless it holds more numbers than files, which shows one
  is missing. `missing_count` comes from the values while there are 256
  or fewer, and from the chunks while they are kept.
  [rangeChunks and fieldCounter.summary](../../internal/pathsummary/fields.go) ·
  [TestDenseRangeIsCheckedToTheBound and TestMissingNumbersAreCountedExactly](../../internal/pathsummary/fields_test.go)
- `truncated` coverage means the inventory had gaps or the folder read
  left out entries for the reasons above. The counts and sizes describe
  what the summary could include.
  [compute and claim](../../internal/service/filesystem_path_summary.go) ·
  [PathPatterns](../../internal/storage/path_summary.go) ·
  [TestFilesystemPathPatterns, runs scope cases](../../internal/service/filesystem_path_summary_test.go)

- An inventory-source request with no inventory in use gives `INVENTORY_REQUIRED` (`no_inventory`). A
  listing that cannot be read as recorded gives `INVENTORY_NOT_USABLE`
  (`unreadable`).
  [PathPatterns](../../internal/storage/path_summary.go) ·
  [TestInventoryPathPatterns](../../internal/server/summary_test.go) ·
  [TestPathPatternsAnswersARefusedListingAsUnreadable](../../internal/storage/path_summary_test.go)
- The read remembers up to 1,000,000 distinct files with several names
  (`maxLinkedFiles`). The next one gives `INVENTORY_NOT_USABLE`
  (`multi_name_limit`).
  [maxLinkedFiles](../../internal/service/filesystem_inventory_measure.go) ·
  [FilesystemPatterns and claim](../../internal/service/filesystem_path_summary.go) ·
  [TestFilesystemPathPatterns, identity cap](../../internal/service/filesystem_path_summary_test.go)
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
  [PathPatterns and patternsFileLimit](../../internal/storage/path_summary.go) ·
  [LargeBucketPatterns and BucketFiles](../../internal/service/path_summary.go) ·
  [TestPathPatternsOfALargePath](../../internal/storage/path_summary_test.go) ·
  [TestLargePathsAreNotReadOnRequest](../../internal/service/figures_patterns_test.go) ·
  [TestSummaryOfALargeFolder](../../internal/server/summary_large_test.go)
- The inventory read's 30-second deadline (`patternsLimit`) gives `PATH_PATTERNS_TIME_LIMIT`
  instead of a summary. Its `entries_read` is a lower bound on the number
  of entries in the folder. It counts distinct entries read, including
  directories, links and extra names, once across the two passes. A caller
  that cancels first gets `CANCELED`.
  [compute](../../internal/service/filesystem_path_summary.go) ·
  [patternsLimit, GetPathPatterns and patternsTimedOut](../../internal/server/summary.go) ·
  [TestSummaryTimeLimit](../../internal/server/summary_limit_test.go)

## Layouts from one read

The two passes are three pieces: a `Sampler` per scope, `Learn` and a
count. Samplers of disjoint files merge exactly, so one read can feed a
Sampler per registered path and fold each into the paths above it.
[Sampler and Merge](../../internal/pathsummary/sample.go) ·
[TestSamplerMergeIsExact](../../internal/pathsummary/sampler_test.go)

`Rules.Summarize` then answers from memory. A scope whose files all fit
in its Sampler is counted, as the second pass would count it. A larger
scope gets an estimate labeled `sample_estimate`: rows of file names
only, each with its estimated share of files, and no bytes or field
profiles.
[Rules.Summarize](../../internal/pathsummary/estimate.go) ·
[TestSummarizeFromSample](../../internal/pathsummary/summarize_test.go) ·
[TestEstimateIgnoresBytes](../../internal/pathsummary/estimate_test.go)

Rules also encode as versioned JSON. Loaded rules count a later listing
exactly with `Rules.Recount` on one lane, or `Rules.Count` on several,
whose lanes merge into the same summary.
[RulesFormat and Rules.Recount](../../internal/pathsummary/rules_json.go) ·
[Count](../../internal/pathsummary/count.go) ·
[TestLoadedRulesCountAlike](../../internal/pathsummary/rules_json_test.go) ·
[TestCountOnLanesIsRecount](../../internal/pathsummary/count_test.go)

`inventory analyze` uses these pieces to store every registered path's
layouts, which `summary` answers from with no read; see
[the record](record.md#stored-totals). A stored estimate answers only a
path of more than `storage.ScanFileLimit` objects: a smaller one is read
on request, so a count never makes its summary less exact. The estimate
answers it only where that read is refused: by a read-only server over
an inventory in an object store, or for a listing that cannot be read.
Counting against rules covers the root, each folder with nothing
registered below it and each folder above that limit.
[PathPatterns and listingRefused](../../internal/storage/path_summary.go) ·
[patternCountable](../../internal/storage/figures_patterns.go) ·
[TestCountLeavesSmallPathsExact](../../internal/service/figures_patterns_test.go) ·
[TestPathPatternsReadsASmallPathOverItsEstimate](../../internal/storage/path_summary_test.go)

A build sizes each path's sample so that the samples of every path hold
at most about `patternBudget`, 4,000,000 names: about 0.8 GB at about 100
bytes a name with its key. A path's limit (`patternLimit`) is that budget
shared among the paths, the root included, kept between 256
(`patternLimitLeast`) and 4,096 (`patternLimitMost`); the answer reports it
as `sample_limit`. Past 15,625 paths each sample holds 256 names and the
budget gives way: 20,000 paths hold 5,120,000 names. Each sample also
keeps up to 32 of its largest files (`heavySlots`), up to 640,000 more
names for 20,000 paths. A registration and a refresh of a folder sample
with the limit the registered paths set then, as a count would.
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
4,096. The count is still shown, unless the new rules also hold more
than the count matched by the same margin: the estimate is then shown.
[settle and coverageMargin](../../internal/storage/figures_patterns.go) ·
[TestStoredRulesAtSmallSamples](../../internal/storage/figures_patterns_test.go)

A count against rules bounds the evidence of a numeric field by the
objects of the listing it reads, not by those the rules were learned
from, so that counting the same files gives the same answer on any
ranges and as a read of the inventory does.
[Count on lanes](../../internal/pathsummary/count.go) ·
[TestCountOnLanesIsRecount](../../internal/pathsummary/count_test.go)

## Not built

A listing of names alone gives `NOT_IMPLEMENTED`.
[FilesystemPatterns](../../internal/service/filesystem_path_summary.go) ·
[TestFilesystemPathPatterns, names alone](../../internal/service/filesystem_path_summary_test.go)

Support for names-only listings, using the page index to prove a folder has
no files with several names, and faster reads for very large folders are
not built yet.

## Not checked

Discovery does not prove it found every family of names. The lengths
come from the inventory listing and are unchecked against the files
on disk now.
[Sampler.training](../../internal/pathsummary/sample.go) ·
[compute](../../internal/service/filesystem_path_summary.go) ·
[TestHeavyFileSurvivesUniformCutoff](../../internal/pathsummary/pattern_discovery_test.go) ·
[TestFilesystemPathPatterns, unknown length](../../internal/service/filesystem_path_summary_test.go)
