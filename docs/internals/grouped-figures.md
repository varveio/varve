# Ownership of grouped figures

A grouped path query chooses the basis for each storage separately. With a selected
inventory it assigns each listed file to one registration.

Without one it has only stored observations, which can overlap and have different
dates. Preserve that distinction even if the results happen to agree for your fixture.
[PathGroup rules](../../api/v1/spec/api/schemas/PathGroup.md) ·
[GroupPaths](../../internal/storage/path_query.go)

## With a selected inventory

Keep **all** registrations when finding the nearest owner, including registrations the
query filtered out. The SQLite query supplies each matched path's effective tag values.

For a key, the closest setting on the path or its ancestors wins. Include untagged
paths in the partition. [Group members](../../internal/sqlite/query_paths.go) ·
[Tag lookup](../../internal/sqlite/query.go)

`groupListing` marks matching ancestors as listed before awarding ownership. That is
how an empty folder, or a folder whose files all belong to a deeper registration, keeps
a measured zero.

A file assigned to an unmatched registration stays there. Filtering the candidates
before choosing the owner would move bytes between values.
[Listing walk](../../internal/service/inventory_group.go) ·
[TestQueryGroupsFromSelectedInventory](../../internal/service/inventory_group_test.go)

For a linked file, choose the deepest registration containing a name. Compare listing
key bytes to break ties independently of worker order. A rename can therefore change
the winner on a subsequent listing.

A usage report makes the same comparison among names in its requested scope. For names
`a/x` and `b/c/y` with both containing folders registered, a grouped query selecting
only `a` credits it nothing. A usage report scoped to `a` sees only `a/x` and credits
it there. [PreferOwner](../../internal/usage/links.go) ·
[TestHardLinkOwnerMatchesUsage](../../internal/service/inventory_group_links_test.go)

| Condition | Contribution |
|---|---|
| Measured file lacks a positive link count, or a multi-name file lacks device or inode | Omit its name's count, length and allocation. Mark its affected figure truncated. |
| An identifiable linked name lacks length or time | Count the file once. Keep the corresponding fact unknown for the file whichever name wins. Missing length or time alone does not truncate coverage. |
| Observation is newer than the listing end and independent of the inventory | Set the path's figure aside and count it as truncated. A figure written into this inventory still belongs to it. |
| Path registered after the listing ended, never observed and unlisted | Count it as unobserved. A listed path owning zero files contributes zero. |

Located gaps qualify the affected paths. An unlocated gap can qualify every match.
Partial byte sums carry the count of omitted facts.

The tests distinguish missing identity from missing facts and a missing measurement
from zero.
[TestGroupOmitsFilesWithoutLinkIdentity and TestGroupKeepsMissingFactsFromAnotherName](../../internal/service/inventory_group_links_test.go)
·
[TestGroupListedPaths and TestQueryGroupsFromATruncatedInventoryAreTruncated](../../internal/service/inventory_group_marks_test.go)

## Without a selected inventory

Group by the outermost contributing measurement for each value. An unobserved parent
cannot suppress a measured child.

A parent observed absent has no figure either, but it has been observed. Neither case
supplies a zero to stand in for a missing measurement.

Suppose a parent measures 100 bytes, including its 40-byte child.

If both paths have the same value, the group contributes 100. If their values differ,
the two groups contribute 100 and 40 and `overlaps` is true. Do not add those values.

Even when `overlaps` is false, siblings can have measured two names of the same file.
Separate observations contain no shared inode table.

Keep each contributing time when computing the oldest and newest. Add the known bytes
and count omissions.

An observation alone supplies no price. A value with no known cost retains a null cost.
[TestGroupBySubtree, TestGroupBySubtreeWithAbsentParent and TestGroupBySubtreeWithUnknownLength](../../internal/storage/path_query_test.go)

## From the record alone

`group_figures: record` sets `GroupRecordOnly`, and `selectGroupMembers` then skips
`inventoryInUse`. Every storage uses the subtree rule above with its stored
observations. No listing is read and nothing is priced.
[TestGroupAttributesOnPartitionAndRecordAlone](../../internal/service/inventory_group_attributes_test.go)

## Attribute figures

`group_attributes` gives each member its values of those keys, read once per storage
(`loadGroupAttributes`). `addAttributes` adds each member to its value once, nested or
not, so the ownership rules above do not apply. A number counts in `count`, `sum`,
`min` and `max`; any other value counts in `other_count`. A stored number is at most
2^53 in size, so a sum cannot overflow.
[Group members](../../internal/sqlite/query_paths.go) ·
[addAttributes](../../internal/storage/path_query.go)

## Columns

`group_columns` adds its key to the record's group keys when `group_by` does not name
it. `groupColumns` then groups each value of the one other key again by that key, with
at most `group_limit` values and never more than 50.

Only the keys of `group_by` are unfiltered (`GroupUnfilteredKeys`). A hidden key of the
columns keeps its condition, so it admits no GroupOnly member and reads no other
inventory.

A group states the basis of its own storages: `groupFromDomain` counts the partitioned
ones among them. A cell finds overlaps among its row's paths alone, so a column's cells
are not checked against each other.
[groupColumns](../../internal/server/query.go) ·
[TestHiddenGroupColumnsReadNoOtherPaths and TestGroupBasisCountsItsOwnStorages](../../internal/service/inventory_group_columns_test.go)

## Summary

`include: summary` sets `Summary`, so the record reads the members even without
`group_by`. `SummarizePaths` gives every member the null value and calls `GroupPaths`,
so the summary follows the rules above as one value. A GroupOnly member is left out.
[SummarizePaths](../../internal/storage/path_query.go) ·
[TestSummaryIsTheOneValueOfAllPaths](../../internal/service/inventory_group_attributes_test.go)
