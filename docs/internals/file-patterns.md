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
[discoverRules and claimSample](../../internal/pathsummary/learn.go) ·
[Rules.recount](../../internal/pathsummary/learn.go) ·
[dirCache.record](../../internal/pathsummary/recount.go) ·
[TestDiscoveryBackfillsAfterTitleCollisions](../../internal/pathsummary/discover_test.go) ·
[TestFilesystemPathPatterns, first name and exact partition](../../internal/service/filesystem_path_summary_test.go)

### Engine layers

The `internal/pathsummary` package is organized into four layers so that
every heuristic sits behind an explicit corroboration gate and never
affects exact accounting:

| Layer | Responsibility | Key files |
|---|---|---|
| 1. Lexical tokenizer | Splits one segment into literal runs and typed or provisional captures without looking at siblings. Emits fixed tokens (dates, timestamps, UUIDs, numbers, `key=value` partitions, hex IDs with a digit) alongside provisional tokens (`prefixCode` for 2–4 uppercase letters before 4+ digits, `upperCode` for 3 uppercase letters, `oneDigit` for isolated digits). | [tokens.go](../../internal/pathsummary/tokens.go) · [vocabulary.go](../../internal/pathsummary/vocabulary.go) |
| 2. Sibling corroboration and discovery | Inspects all sampled siblings together and decides which provisional captures actually vary (`prefixEvidence` opens at 3+ prefixes with 2+ counters each or 2+ prefixes with 4+ counters each; `codeEvidence` opens at 6+ distinct 3-letter codes or 3+ with 2+ repeated and at least 80% uppercase on hyphenated `'e'`, while single-parent `upperCode` pairs open at 4+ files each; `digitEvidence` opens at 3+ digits with shared shape; `idFamilies` unifies opaque fixed-width IDs; `withFolders` finds repeated folder subtrees). Uncorroborated provisional captures are spelled literally into the frozen rule. | [discover.go](../../internal/pathsummary/discover.go) · [token_reading.go](../../internal/pathsummary/token_reading.go) · [folders.go](../../internal/pathsummary/folders.go) · [learn.go](../../internal/pathsummary/learn.go) |
| 3. Exact recount and aggregation | Applies the frozen `Rules` in deterministic `claimOrder` to every eligible path, either single-threaded (`Rules.Recount`) or across caller-managed shards (`Rules.Count`, `CountLane`, `ScopeTally.Merge`). Every file matches at most one row; counts, byte totals, and bounded numeric range bitmaps are exact and order-independent. | [rules.go](../../internal/pathsummary/rules.go) · [recount.go](../../internal/pathsummary/recount.go) · [count.go](../../internal/pathsummary/count.go) · [fields.go](../../internal/pathsummary/fields.go) · [scope_tally.go](../../internal/pathsummary/scope_tally.go) |
| 4. Presentation and wire encoding | Ranks top rows, groups sidecar suffixes (`TableGroups`, `groupFolded`), formats human-readable templates (`renderRow`, `WriteTable`), and serializes `Rules` as clean versioned JSON (`RulesFormat` 3). | [output.go](../../internal/pathsummary/output.go) · [render.go](../../internal/pathsummary/render.go) · [rules_json.go](../../internal/pathsummary/rules_json.go) |

The scanner reads numbers, dates, times, hexadecimal ids, UUIDs and
`key=value` folders as fields and leaves the rest of a name literal. A
number of two digits or more is a field, and so are digits that end a
short word (`v1`, `chr1`) and one number of a pair (`1_1.bin`). Another
one-digit number is spelled in its rule until a sibling shows a wider
number at its place or three values appear there (`numberDistinct`). A
one-digit folder name is a field where a sibling folder shows a wider
number at its place (`1/` beside `10/`) or three such folders hold one
relative shape (`digitEvidence`).

The id reading reads each token of a file name's stem or of a folder
name, a run of letters, marks and ASCII digits, as one capture of kind
`k`, so that `9VXXA7HFT3RT5S69`, `01GDM` and `39f` share a shape, as do
the folders `usr_58a5427674/` and `usr_f30e9199bd/`. Dates, timestamps,
UUIDs and hex ids that the scanner reads whole stay. At each place of a
family, the names of one route in this reading, digits alone are a
number, five values or more of one width with a digit in half of them
may be ids, and anything else is spelled. A group is taken where its own
values are ids and no short code (`S1A` to `S9B`), and where it joins
two keys of the scan and no key that would make a row by itself, other
than a category of folder names, holds half of it (`idFamilies`). Its
rule records the width of each id (`id_widths`), so ids of two widths
are two rules, and `logs/` beside folders of ids stays with the scan.

Discovery gives each sampled name one row, as a count does: it counts
the sample against the rules in `claimOrder` (`claimSample`), and each
row is the tally of the names it gets. A group of ids whose rows then
own too few ids is refused and the rows found again, at most
`claimRounds` times; after that, its paths leave their rows. Where the
search for repeated folders (`withFolders`, step 1 of the [summary
operation](../../api/v1/spec/api/getPathPatterns.md)) admits some, the
sample is counted once more against the final rules, the repeated-folder
rows first. A field of ids that are all hex shows `{hex}` and type
`HEX_ID`; other ids show `{name · N values}`. Discovery, a count and
`Predicate.Matches` read a folder against its rule in one place
(`tokenReader.folderPart`) and a file name by its scan or by
`tokenReader.fit`.
[numberDistinct and digitEvidence](../../internal/pathsummary/discover.go) ·
[idFamilies, idPlace, idCount and tokenReader.fit](../../internal/pathsummary/token_reading.go) ·
[discoverRules and claimSample](../../internal/pathsummary/learn.go) ·
[idValueType](../../internal/pathsummary/evidence.go) ·
[claimOrder, folderSegment and folderPart](../../internal/pathsummary/rules.go) ·
[TestIDReadingRows](../../internal/pathsummary/id_reading_test.go) ·
[TestOneOwnerPerNameEverywhere](../../internal/pathsummary/ownership_test.go) ·
[getPathPatterns](../../api/v1/spec/api/getPathPatterns.md) ·
[TestLayoutFixtures](../../internal/pathsummary/layout_fixtures_test.go)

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
  [discoverRefusing](../../internal/pathsummary/discover.go) ·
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
  or fewer, and from the chunks while they are kept. A field gives up its
  chunks for a number further from its first than the scope's files and
  one chunk more; past that span no count comes from the chunks, so that
  the answer is the same on any split of the files among lanes.
  [rangeChunks and fieldCounter.summary](../../internal/pathsummary/fields.go) ·
  [TestDenseRangeIsCheckedToTheBound and TestMissingNumbersAreCountedExactly](../../internal/pathsummary/fields_test.go) ·
  [TestMissingCountAcrossLanes and TestMissingCountWithinTheScopeBound](../../internal/pathsummary/selection_test.go)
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

Rules also encode as versioned JSON, with `RulesFormat` and the
algorithm name `sample-frozen-15`. Rules of another format or algorithm,
or whose predicates a count could not apply or would misread, such as a
rule of ids without one width for each id or an alternative path of
another template, are refused when loaded and learned again; a stored
summary keeps the algorithm name it was made with. Loaded rules count a
later listing exactly with `Rules.Recount` on one lane, or `Rules.Count`
on several, whose lanes merge into the same summary.
[RulesFormat, Rules.wellFormed and Rules.Recount](../../internal/pathsummary/rules_json.go) ·
[Predicate.wellFormed](../../internal/pathsummary/rules.go) ·
[FolderRule.wellFormed](../../internal/pathsummary/folders.go) ·
[Count](../../internal/pathsummary/count.go) ·
[TestLoadedRulesCountAlike and TestMalformedRulesAreRefused](../../internal/pathsummary/rules_json_test.go) ·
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
4,096. The count is still shown, unless the rows the estimate shows
hold more than the count's rows matched by the same margin: the
estimate is then shown.
[settle and coverageMargin](../../internal/storage/figures_patterns.go) ·
[TestStoredRulesAtSmallSamples](../../internal/storage/figures_patterns_test.go)

A count against rules bounds the evidence of a numeric field by the
objects of the listing it reads, not by those the rules were learned
from, so that counting the same files gives the same answer on any
ranges and as a read of the inventory does.
[Count on lanes](../../internal/pathsummary/count.go) ·
[TestCountOnLanesIsRecount](../../internal/pathsummary/count_test.go)

## Measuring a change

`BenchmarkLearnAndRecount` measures learning rules from a sample of
4,096 names and counting the listing against them, in time and
allocations. `mixed` holds every kind of name discovery reads, ids and
one-digit numbers among them; `ordinary` holds none of those, so it
shows what the readings cost where they find nothing. `idfolders`,
`prefixes` and `alternatives` stress folders of ids, groups of short
ids and rows of many paths.
[BenchmarkLearnAndRecount](../../internal/pathsummary/learn_bench_test.go)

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
