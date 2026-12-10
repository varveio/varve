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
[Summary operation](../../api/v1/spec/api/getFilePatterns.md) ·
[FilePatternSummary](../../api/v1/spec/api/schemas/FilePatternSummary.md) ·
[FilesystemLayouts](../../internal/service/filesystem_path_summary.go) ·
[TestFilesystemFilePatternSummary](../../internal/service/filesystem_path_summary_test.go)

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
[TestFilesystemFilePatternSummary, first name and exact partition](../../internal/service/filesystem_path_summary_test.go)

A single-name file needs neither number. An unread entry, a missing or
zero link count, or an incomplete pair for a file with several names
leaves a gap. When the listing stops at mounts, the walk
also skips folders whose device is unknown or differs from the inventory
root's device. It skips their descendants too, even when the requested
folder is inside one.
[compute and claim](../../internal/service/filesystem_path_summary.go) ·
[PathLayouts](../../internal/storage/path_summary.go) ·
[TestFilesystemFilePatternSummary, runs scope cases](../../internal/service/filesystem_path_summary_test.go)

## How the rows are made

Pass 1 samples eligible names to find repeating patterns. The sample
can change which patterns are found.
[trainingSet](../../internal/pathsummary/sample.go) ·
[laneState.digest](../../internal/pathsummary/scanner.go) ·
[TestHeavyFileSurvivesUniformCutoff](../../internal/pathsummary/pattern_discovery_test.go)

Pass 2 uses the fixed candidates and credits each file to at most
one row. Field profiles and examples come from this count over the
whole folder.
[discoverSample](../../internal/pathsummary/discover.go) ·
[compute](../../internal/pathsummary/scanner.go) ·
[dirCache.record](../../internal/pathsummary/recount.go) ·
[TestDiscoveryBackfillsAfterTitleCollisions](../../internal/pathsummary/discover_test.go) ·
[TestFilesystemFilePatternSummary, first name and exact partition](../../internal/service/filesystem_path_summary_test.go)

Files from dropped rows go to `outside`.
The rows add up to `covered`. Adding `outside` gives `subtree` in
file count and known length.
[publishRows](../../internal/pathsummary/scanner.go) ·
[TestCappedFamilyIsCountedOutside](../../internal/pathsummary/display_test.go)

A measure sums known file lengths. Its size is null when it contains files
and none has a known length. A Filesystem summary reports known space on disk
in `allocated_bytes` for measures and file examples.
[compute](../../internal/pathsummary/scanner.go) ·
[filePatternMeasure and layoutFiles](../../internal/server/summary.go) ·
[TestFilesystemFilePatternSummary, unknown length and first name and exact partition](../../internal/service/filesystem_path_summary_test.go)

## Limits

- Discovery uses up to 65,536 eligible names (`InferenceSampleK`). Above
  that cap, up to 32 places go to the largest files (`heavySlots`), and
  deterministic priority fills the rest. A name picked both ways takes
  one place.
  [InferenceSampleK](../../internal/pathsummary/summary.go) ·
  [heavySlots and trainingSet](../../internal/pathsummary/sample.go) ·
  [TestHeavyFileSurvivesUniformCutoff](../../internal/pathsummary/pattern_discovery_test.go)
- The second pass counts up to 50 candidates (`FrozenRouteLimit`) and
  the answer keeps up to 15 groups (`TemplateMaxRows`).
  [FrozenRouteLimit and TemplateMaxRows](../../internal/pathsummary/summary.go) ·
  [discoverSample](../../internal/pathsummary/discover.go) ·
  [publishRows](../../internal/pathsummary/scanner.go) ·
  [TestDiscoveryBackfillsAfterTitleCollisions](../../internal/pathsummary/discover_test.go) ·
  [TestCappedFamilyIsCountedOutside](../../internal/pathsummary/display_test.go)
- `truncated` coverage means the inventory had gaps or the folder read
  left out entries for the reasons above. The counts and sizes describe
  what the summary could include.
  [compute and claim](../../internal/service/filesystem_path_summary.go) ·
  [PathLayouts](../../internal/storage/path_summary.go) ·
  [TestFilesystemFilePatternSummary, runs scope cases](../../internal/service/filesystem_path_summary_test.go)

- An inventory-source request with no inventory in use gives `INVENTORY_REQUIRED` (`no_inventory`). A
  listing that cannot be read as recorded gives `INVENTORY_NOT_USABLE`
  (`unreadable`).
  [PathLayouts](../../internal/storage/path_summary.go) ·
  [TestInventoryFilePatternSummary](../../internal/server/summary_test.go) ·
  [TestPathLayoutsAnswersARefusedListingAsUnreadable](../../internal/storage/path_summary_test.go)
- The read remembers up to 1,000,000 distinct files with several names
  (`maxLinkedFiles`). The next one gives `INVENTORY_NOT_USABLE`
  (`multi_name_limit`).
  [maxLinkedFiles](../../internal/service/filesystem_inventory_measure.go) ·
  [FilesystemLayouts and claim](../../internal/service/filesystem_path_summary.go) ·
  [TestFilesystemFilePatternSummary, identity cap](../../internal/service/filesystem_path_summary_test.go)
- The inventory read's 30-second deadline (`filePatternsLimit`) gives `FILE_PATTERNS_TIME_LIMIT`
  instead of a summary. Its `entries_read` is a lower bound on the number
  of entries in the folder. It counts distinct entries read, including
  directories, links and extra names, once across the two passes. A caller
  that cancels first gets `CANCELLED`.
  [compute](../../internal/service/filesystem_path_summary.go) ·
  [filePatternsLimit, GetFilePatterns and filePatternsTimedOut](../../internal/server/summary.go) ·
  [TestSummaryTimeLimit](../../internal/server/summary_limit_test.go)

## Not built

A listing of names alone gives `NOT_IMPLEMENTED`.
[FilesystemLayouts](../../internal/service/filesystem_path_summary.go) ·
[TestFilesystemFilePatternSummary, names alone](../../internal/service/filesystem_path_summary_test.go)

Support for names-only listings, using the page index to prove a folder has
no files with several names, and faster reads for very large folders are
not built yet.

## Not checked

Discovery does not prove it found every family of names. The lengths
come from the inventory listing and are unchecked against the files
on disk now.
[trainingSet](../../internal/pathsummary/sample.go) ·
[compute](../../internal/service/filesystem_path_summary.go) ·
[TestHeavyFileSurvivesUniformCutoff](../../internal/pathsummary/pattern_discovery_test.go) ·
[TestFilesystemFilePatternSummary, unknown length](../../internal/service/filesystem_path_summary_test.go)
