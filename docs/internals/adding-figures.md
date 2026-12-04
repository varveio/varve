# Add a figure to a usage report

Decide which rows may be summed before adding a figure to the tally, a wire response or
a display. Use one read for every part of a breakdown. The usage engine's
[partition tests](../../internal/usage/panels_test.go) and
[hard-link tests](../../internal/usage/links_test.go) provide fixtures where the wrong
choice changes the answer.

## 1. Define the contract

For a public figure, edit the applicable OpenAPI fragment, such as the
[UsageFigures schema](../../api/v1/openapi/components/schemas/UsageFigures.yaml),
and the specification that owns its meaning. Define the unit, the population it counts
and when it is null or a lower bound.
[UsageFigures rules](../../api/v1/spec/api/schemas/UsageFigures.md) ·
[Usage operation](../../api/v1/spec/api/getUsage.md)

If the change affects a command, update its [CLI fragment](../../api/v1/cli/) and
the corresponding [CLI rules](../../api/v1/spec/cli/). Run `make generate` to rebuild
the bundles, generated types, help and reference pages.
[Contribution guide](../../CONTRIBUTING.md#generated-code) ·
[TestCommittedBundles](../../internal/contracttool/contract_test.go)

## 2. Choose the population and unit

Identify the storage kind, requested path, filters and source. For a folder, `subtree`
describes files beneath it.

An exact object has its own entry and class figure. Keep that entry distinct from the
subtree beside it.
[TestGetUsageObjectWithoutLength](../../internal/server/usage_test.go)

A directory contributes blocks to space on disk and no file length. Bucket objects have
lengths and no disk allocation.
[Usage summary](../../internal/storage/usage_summary.go)

Keep a missing measurement distinct from an empty measured set. Sum known bytes and
carry omitted-file or omitted-entry counts through to the response.
[Read sources and coverage](reading-figures.md)

## 3. Compute the figure and carry it into the summary

| Relationship to the total | Where to make the change |
|---|---|
| Direct files plus immediate child subtrees | Use the folder buckets in the [usage tally](../../internal/usage/tally.go). For a Bucket these partition file counts and lengths when every child is included. On disk, two folders can each count a name of the same file. |
| Exclusive registered shares plus unregistered | Assign each file to one slot in the [registration index](../../internal/usage/registered.go). Count registrations within the report's scope. Include the unregistered slot when checking the partition. |
| Inclusive registered subtrees | Roll each slot into its registered ancestors and remove duplicate linked-file claims within each ancestor. Nested rows overlap. The report ranks at most ten registered rows, so even the displayed exclusive shares can fall short. |
| Classes or tag values | Bucket class measures partition the listed objects, including objects with no class. For grouped paths, use the [group's ownership and overlap rules](grouped-figures.md). |
| File-pattern rows | Give each file to one chosen row or to `outside`. Move files from dropped candidates to `outside`. File count and known length reconcile with `subtree`. On disk include `other_entries` when reconciling allocation. [File-pattern rules](../../api/v1/spec/api/getFilePatterns.md#how-the-rows-are-made) |

For example, a Bucket prefix contains 10 direct bytes, 50 under an unregistered child,
and 40 under a registered child. Its subtree is 100. If the prefix is registered, its
own share is 60.

Adding the two registered *subtrees* gives 140. A direct figure cannot stand in for an
exclusive figure.
[TestOwnSizeLeavesOutRegisteredChildren](../../internal/usage/panels_test.go) ·
[TestComputeCountsEveryObjectOnceInEachBreakdown](../../internal/usage/usage_test.go)

Both live and saved Filesystem reports feed the usage tally. Check that `LiveUsage`
supplies the same inputs the figure needs from a saved listing. Carry the tally's result into
`storage.Summary` through `inventorySummary`, which both readers use. For an exact
Bucket object, follow `bucketObjectSummary` in the same file.
[LiveUsage](../../internal/service/live_read.go) ·
[Usage summary](../../internal/storage/usage_summary.go)

For Filesystems, keep file length separate from allocation in folders, age and size
bands, types, timelines and largest-file rows. An inspection folder includes directory
blocks, while a largest-file row carries that file's allocation. A Filesystem has no
estimated storage cost.
[TestFilesystemFiguresAreOneMeasure](../../internal/service/one_measure_test.go)

For Bucket cost, pass class counts and per-object billable bytes to pricing. Sum exact
amounts before formatting any row. Two rounded child amounts may exceed the rounded
parent.

Preserve the integer counts even where six places round a positive price to zero.
[Cost estimates](cost-estimates.md)

## 4. Expose and render

Map the summary to `PathUsage` in `usageFromDomain`. For a figure inside a requested
analysis panel, follow the panel conversion as well. Check the serialized value and
its omission counts in the usage response tests.
[Usage wire conversion](../../internal/server/usage.go) ·
[Analysis wire conversion](../../internal/server/usage_analysis_wire.go) ·
[TestGetUsageOfABucket](../../internal/server/usage_test.go)

Update the `du` table and its adaptive terminal view for the rows that use the figure.
Check the CLI's treatment of unknown measures and folded rows.
[Table rows and columns](../../internal/cli/du.go) ·
[Adaptive view](../../internal/cli/du_view.go) ·
[TestDuFilesystemFigures](../../internal/cli/du_redact_test.go) ·
[TestDuViewUnknownMeasures](../../internal/cli/du_view_test.go)

In `StorageOverview.tsx`, follow the figure to its totals, folder rows or panel.
Carry the same coverage and null rules through the visible values and folded rows.
[Browser usage report](../../ui/src/overview/StorageOverview.tsx) ·
[Browser folder tests](../../ui/src/overview/folders.test.tsx)

## 5. Check the sums and the outputs

- Include a registered child, an unregistered child and a direct file. Check exclusive shares against the whole population before display limits.
- Give one file names in two children. Both can show 100% of the parent's file count. Check exclusive ownership separately. [TestFilesystemMeasurePartitionsHardLinks](../../internal/usage/links_test.go) · [Browser folder tests](../../ui/src/overview/folders.test.tsx)
- Cap a pattern family and verify its omitted rows still contribute to the total. [TestCappedFamilyIsCountedOutside](../../internal/pathsummary/display_test.go)
- Mix a priced object below its class minimum with an unpriced object. Check the unrounded sum, the wire amount, and the displayed lower bound. [Storage cost tests](../../internal/storage/usage_cost_unsized_test.go) · [CLI cost tests](../../internal/cli/cost_test.go) · [Browser cost tests](../../ui/src/overview/cost.test.tsx)
- Compare live and saved Filesystem results on the same files. The parity test checks length, allocation, shared identities and coverage across both reads. [TestLiveUsageMatchesSavedFilesystem](../../internal/service/live_parity_linux_test.go)

Run the package and renderer tests, then check generated output. Run
`go test -count=1 -p 2 ./internal/pathsummary` as well if you changed the pattern rows.

```sh
go test -count=1 -p 2 ./internal/usage ./internal/storage ./internal/server ./internal/cli ./internal/service
npm test --prefix ui
make generate-check
```
