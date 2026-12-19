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

The scanner reads numbers, dates, times, hexadecimal ids, UUIDs and
`key=value` folders as fields and leaves the rest of a name literal. A
number of two digits or more is a field. In a file name, digits that end
a word after one to five lowercase letters (`v1`, `chr1`) are a counter,
a field as wider numbers are, and so is a one-digit number of a pair
joined by an underscore or a hyphen (`1_1.bin`, `__7_15`) or one after a
space or a dot between digits (`Track 1`, `1.5`), however few values
appear. Another one-digit number in a file name, at its start
(`1_a.bin`), after a delimiter (`part-1`), or as the one run of digits in
a word (`M1`, `res1km`), is a field where a sibling shows a wider number
at its place or three values appear there (`numberDistinct`); one after a
delimiter at the end of the stem also opens where the siblings of every
folder vary it alike, as a short code does (`siblingCodes`). Until then
the rule spells it, or fixes its value. In a word of several runs of
digits, a run of one digit stays literal and a wider run is a number
(`r1i12p1f1` reads `12`). A one-digit folder name (a bare
number, a dotted version or a trailing counter) is a field where a
sibling folder shows a wider number at its place (`1/` beside `10/`), or
three such folders hold one relative shape (`digitEvidence`), at most
`formLimit` shapes at a place.

The id reading reads each run of letters, marks and ASCII digits in a
file name's stem, or in a whole folder name, a token, as one capture of
kind `k`, so that `9VXXA7HFT3RT5S69`, `01GDM` and `39f` beside `006`
share a shape, and so do the folders `usr_58a5427674/` and
`usr_f30e9199bd/`. Captures the scanner reads whole and that are not
plain numbers or short codes stay: dates, years, timestamps, UUIDs, hex
ids and commits, where in a folder name the scanner reads a year, a
compact date or a hex id only as the whole name. Hidden files and folders,
descriptors and the key of a `key=value` folder are not read so. A family
is the file names, or the names of sibling folders, each once however
many parents hold it, of one route in this reading, its numbers and dates
taken alike. At each token place, the family's distinct values decide
what a token is:

- digits alone at every name: a number, a field where a value is wider
  than one digit or three values appear, spelled otherwise;
- five values or more of its width in characters, at least half with a
  digit: an id, a field;
- anything else: spelled, so that names that differ there fall into
  different groups.

A group is taken only where, among its own distinct values, each id
place again has five values or more, at least half with a digit, at
least two and a quarter of them are neither digits alone, a word and a
counter (`fig1`) nor a year and a quarter (`2023Q1`, `1Q2023`), and they
are no short code: fewer than five characters that all have one
character at one place (`S1A` to `S9B`, `H1N1` beside `H3N2`). The rule
stops there: a code of five characters or more, such as `S1A01` to
`S5E05`, is read as ids. A group leaves to the scan the names of a
scanner key it holds less than half of, as `ua100m` beside `ua10m` and
`ua1000m`; it must then join two scanner keys or more, and no key that
would make a row by itself, other than a category of folder names, may
hold half of it. Where that key makes a row whose rule has as many free
and pinned captures as the group's, such as `ua{1}m`, it claims those
names first in a count, as it has fewer captures of ids; where it makes
none, or its rule has more free captures, such as `ua{1}m{2}` beside
`ua10m20`, a name of the group's width goes to the group's rule. Ids of
one width make a group, and its rule records the width of each id
(`id_widths`): an id capture takes a token of that width alone, so ids
of two widths are two rules, and `logs/` or `run12/` beside folders of
four-character ids stays with the scan. Rules of two groups that share a
template are one row, the second an alternative path. Families of words
are not read.

Discovery then decides which row owns each sampled name as a count does:
after the rows of file names are found and their sibling fields widened
(`widenSiblingFields`), it counts the sample against their rules in
`claimOrder`, each name going to the first rule that accepts it, and
each row is the tally of the names that count gives it, its rule as
discovery made it (`claimSample`); a row given none is left out. The ids
of a group are those of every row whose path takes the same rules to the
group's rule, below folders pinned alike (`groupKey`), so that the rows
of the kinds of file in folders of ids are weighed together. A group
whose ids so counted are too few (`idCount.ids`), none included, is
refused, its names go back to their keys of the scan, and the rows are
found again, at most `claimRounds` times. In the last, the paths of the
groups that still own too few ids leave their rows and the sample is
counted again until none does: their names go to the rules that claim
them next, or to none. Where the search for repeated folders
(`withFolders`, step 2 of the [summary
operation](../../api/v1/spec/api/getPathPatterns.md)) admits some, the
sample is counted once more against those final rules, the
repeated-folder rows first, and groups of ids are weighed again on what
they then own. So discovery and a count give each name one row: a file
goes to the repeated-folder row that accepts it, or else to the rule
with the fewest free captures that accepts it, then the one with the
most pinned captures, then the one with fewer captures of ids
(`claimOrder`). A group of folders is one folder of the walk, whose
files make rows as any folder's do: each kind of file inside makes its
own row, which counts only the folders that hold that kind. The scan
reads a run of two digits or more inside a folder name as a number and
the rest literally, so without this reading each such id would be a
folder of its own.

A field of ids takes the type its values share: a value of eight hex
digits or more (`hexID`) is a hex id, one of letters alone a word, and
any other a name. Ids that are all hex show `{hex}` and type `HEX_ID`, as
a bare hex folder does, and other ids show `{name · N values}`.
Discovery, a count and `Predicate.Matches` make a folder's segment in one
place (`folderSegment`), which keeps the scan of a year and spells a
short hex name with a letter whole, and read it against its rule in one
place (`tokenReader.folderPart`); a file name is read by its scan, or by
`tokenReader.fit` where its rule reads ids or spells a one-digit number.
A count reads each folder of a directory once for all its rules.
[numberDistinct and digitEvidence](../../internal/pathsummary/discover.go) ·
[idFamilies, idPlace, idCount and tokenReader.fit](../../internal/pathsummary/token_reading.go) ·
[discoverRules and claimSample](../../internal/pathsummary/learn.go) ·
[idValueType](../../internal/pathsummary/evidence.go) ·
[claimOrder, folderSegment and folderPart](../../internal/pathsummary/rules.go) ·
[TestIDFoldersAreOneField](../../internal/pathsummary/folder_ids_test.go) ·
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
algorithm name `sample-frozen-10`. Rules of another format or algorithm,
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

`BenchmarkLearnAndRecount` measures the cost of learning rules from a
sample of 4,096 names of a listing and counting the listing against
them, in time and allocations per run. `mixed` is about 26,000 files of
every kind of name discovery reads, ids and one-digit numbers among
them. `ordinary` is about 21,000 files of dates, counters, hex ids,
UUIDs and partitions, in which discovery reads no id and no one-digit
number, so that it shows what those readings cost where they find
nothing. Both hold a family of repeated folders. `idfolders` is 2,000
folders named by ids, each holding the same 15 kinds of file, `prefixes`
676 groups of six short ids in one folder, and `alternatives` folders of
ids of 50 widths that each hold the same 50 kinds of file, whose rows
have many paths.
[BenchmarkLearnAndRecount](../../internal/pathsummary/learn_bench_test.go)

`TestCorpusEvaluate` measures discovery over a corpus of cached folder
listings, which stays outside the repository, and is skipped unless
`VARVE_LAYOUT_CORPUS` names the corpus's manifest: a JSON object whose
`folders` each carry an `id`. Each folder's listing is a gzip TSV of size
and key, relative to the folder, at `VARVE_LAYOUT_CACHE/<id>.tsv.gz`. It
writes one JSON line per folder to `VARVE_LAYOUT_OUT`: whether the answer
abstains, its coverage, its rows with their fields, and the time to learn
and to count. `VARVE_LAYOUT_LIMIT` sets each folder's sample, 4,096 names
unless set, 0 for a count of the whole listing; `VARVE_LAYOUT_ONLY` keeps
the folders whose ids it lists, comma separated; `VARVE_LAYOUT_WORKERS`
sets how many folders run at once. A listing that is not cached is left
out; one that cannot be read fails the run. Comparing the lines of two
builds folder by folder shows which answers a change moves: folders
shown or abstaining, coverage, and rows whose fields hold nearly as many
values as files.
[TestCorpusEvaluate](../../internal/pathsummary/corpus_eval_test.go)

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
