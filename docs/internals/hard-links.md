# Counting hard links

A directory total counts a file once if any of its names is inside that directory.
Start a fresh tally for each read. Keep claims separate for each prefix within the
read.

A global set of visited inodes would make one sibling lose a file because another
sibling saw it first. [Walk and tally](../../internal/localfs/observe_walk.go) ·
[TestObserveManyCountsAHardLinkedFileOnceWithinEachPath](../../internal/localfs/observe_test.go)

Suppose `a/report` and `b/copy` name the same 100-byte file. Each folder counts one
file and 100 bytes of length. Their parent also counts one.

The two child counts describe two scopes. Exclusive owners serve a different purpose.
[Grouped ownership](grouped-figures.md)

## Evidence for identity

A link count of one suffices to identify a single-name entry. Multiple names require
both device and inode. Those numbers identify a file within a read.

Device numbers can change across mounts and inodes can be reused. A machine usage
report qualifies the pair by input listing so that identical numbers on two inputs
cannot merge files. [FileID and claims](../../internal/usage/links.go) ·
[Mounted inputs](../../internal/usage/mounts.go)

In a refresh tally, directories need their allocation. For a non-directory entry the
tally checks allocation before link evidence. Missing allocation and missing identity
have separate counters.

Both qualify the affected observation and contribute to its I/O exclusions. A symlink's
name can still contribute to the symlink diagnostic.

A counted file of missing length contributes to `unsized_files`. Keep the sum of the
known lengths. [Observation results](../../internal/localfs/observe_results.go)

Keep the directory row at the top of a verified different-device mount and exclude its
blocks and descendants. An unknown device can hide data on this Filesystem and
truncates coverage.

The root's own blocks need separate evidence because a whole-storage listing has no
root row. Use the manifest's root allocation when available.

An unresolved root allocation is an omission. See the
[inventory observer](../../internal/localfs/observe_inventory.go) and
[mount coverage rules](../../api/v1/spec/cli/output-coverage.md#other-disks).

Compare allocation with system `du` only on an unchanged, acyclic scope, with matching
mount policy, root contribution and complete allocation and identity evidence. A
same-device bind mount of an ancestor can count entries again. A device comparison
alone cannot detect that cycle. [Filesystem limits](../guide/known-limits.md)

## Platform and listing evidence

On Windows the live reader uses held directory handles. The root can be renamed after
inspection, and an outside-target link must still be measured as a link. See
[TestWindowsLiveReadKeepsHeldRoot, TestWindowsLiveRootFacts and TestWindowsLiveRefreshMeasuresOutsideTargetLinkItself](../../internal/localfs/observe_live_windows_test.go).

On macOS, firmlink verification checks whether two directory lookups reach the same
directory on the Data volume. This use of file identity is independent of measurement.
[Firmlink verification](../../internal/mounts/bootdisk.go)

For the corresponding Swath tally and listing columns, use the versions selected in
[go.mod](../../go.mod). The release script updates these references when it changes
those dependencies.

- `github.com/varveio/swath@v0.5.0-rc.6` supplies the reader and tally.
- `github.com/varveio/seekparquet/go@v0.4.0` and `github.com/parquet-go/parquet-go@v0.33.0` supply the listing format and Parquet implementation.

Identity also helps recover the on-disk spelling of a name. That check must distinguish
two surviving hard links from two spellings of one name. See
[target resolution](targets.md).

## Which engine to change

| Reader | How it handles names |
|---|---|
| Live or inventory refresh | Feed Swath's `reader/du` tally once for all requested directory prefixes. The inventory adapter walks in key order. A name outside a prefix cannot claim the file in it. [Walk](../../internal/localfs/observe_walk.go) · [Inventory adapter](../../internal/localfs/observe_inventory.go) |
| Whole-listing result | Import and managed completion read committed rows. A measured listing uses a root tally. A names-only listing counts regular names and lacks the evidence for measured refresh or usage. [Import figures](../../internal/service/swath_import.go) |
| Folder contents | Live reads return one row per name. The inventory reader holds back linked entries and feeds them in key order for the displayed folders. Names-only folders and Bucket prefixes can use row summaries. A row sum cannot deduplicate measured disk files. [Live contents](../../internal/localfs/children.go) · [Inventory measurement](../../internal/service/filesystem_inventory_measure.go) |
| Usage report | Replay held names in key order after merging worker tallies. Each inclusive figure has its own claims. Entry-kind counts describe names. Registered, described and tag totals account for overlap. The heaviest-files list shows a hard-linked file once, under the name the total counts it under, so its 200-row cut counts distinct files. [Scan](../../internal/usage/scan.go) · [Registered figures](../../internal/usage/registered.go) · [Heaviest files](../../internal/usage/largest.go) |
| File patterns | Both passes use the first eligible name inside the requested folder. The usage tally supplies inclusive folder figures. A narrower request chooses a name again. [Filesystem layouts](../../internal/service/filesystem_path_summary.go) |
| Buckets | Each listed object is independent. Uploading both names creates two objects. Object row sums need no inode table. [Usage identities](../../internal/usage/links.go) |

A folder refresh can publish a new version of a managed inventory. Registered ancestors
get figures from that version.

If a new link has its other name outside the refreshed range, the unchanged row can
still record a single link. A whole-disk listing updates both names.
[Ancestor measurements](../../internal/service/range_version_figures.go) ·
[Cross-folder hard-link limit](../guide/known-limits.md#a-new-hard-link-can-inflate-a-parent-folders-total)

An optimization that skips identity tracking needs evidence from the listing and range
actually being measured. A cached conclusion from an older listing can double-count a
newly linked file.

A page-wide maximum alone cannot locate a linked row inside a partly overlapping
folder. Preserve count, length, allocation, newest time and missing-data behavior when
a name lies outside the measured folder.

## When the identity table fills

The ordinary cap is one million distinct multi-name identities. It counts files, even
when a file has many names. Each reader uses the accepted batches differently.

| Reader | Outcome at the cap |
|---|---|
| Refresh | The crossing batch contributes nothing. Keep earlier batches as lower bounds and unreached paths unchanged. A descendant independently verified empty can still be complete. Strict publication can refuse the entire read. [Walk](../../internal/localfs/observe_walk.go) · [Publication](refresh-publication.md) |
| Whole-listing result | Retry in key order and retain earlier accepted batches with truncated coverage. Coverage alone does not identify the cap. [Listing tally](../../internal/service/swath_import.go) |
| Inventory folder page | Preserve entries, listing coverage and other facts. Withhold affected directory totals across the page, even for an empty sibling. Count affected rows for the warning. [Page measurement](../../internal/service/filesystem_inventory_measure.go) · [Wire response](../../internal/server/entries_wire.go) |
| Usage, machine usage, grouped queries and file patterns | Refuse the report with `INVENTORY_NOT_USABLE` (HTTP 409), reason `multi_name_limit`. A grouped query can hit the cap anywhere in its listing even when only an empty folder matches. A live disk read has no saved inventory ID. [Usage errors](../../internal/service/swath_usage.go) · [Group walk](../../internal/service/inventory_group.go) · [Live usage](../../internal/service/live_read.go) |

`du` and grouped `find` share the message in [internal/cli/errortext.go](../../internal/cli/errortext.go).
