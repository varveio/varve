# Ownership of grouped figures

A grouped path query chooses the basis for each storage separately. A storage with an
inventory in use adds each listed file once, under its nearest registered path: a Bucket
from the own figures an inventory count stored, a Filesystem from its inventory, which
the query reads. A storage with no inventory in use has only stored observations, which
can overlap and have different dates. Preserve that distinction even if the results
happen to agree for your fixture. No grouped query reads a Bucket's inventory.
[PathGroup rules](../../api/v1/spec/api/schemas/PathGroup.md) ·
[GroupPaths](../../internal/storage/path_query.go)

## A Bucket with an inventory in use

The SQLite query supplies each matched path's effective tag values. For a key, the
closest setting on the path or its ancestors wins. Include untagged paths in the
partition. [Group members](../../internal/sqlite/query_paths.go) ·
[Tag lookup](../../internal/sqlite/query.go)

`storedGroupOwn` reads the own figures and class rows of every registered path, the
unmatched ones included, when the handle's stamp says they were counted for the
inventory in use and the registration generation now; otherwise none. A path whose
registration could not count its figures has none, and its files are the own files
of the nearest registered path above it that has them (`GroupInventory.Holders`). A file owned by
an unmatched registration counts when that registration is inside a matched path: the
filter's tag conditions hold on its tags, read with the matched path's other facts
(`insideRule`). It then joins the members as an unlisted member under its own values,
in the sets it is inside. [insideRule](../../internal/sqlite/query_inside.go) A query
that leaves automatic registrations out takes none as a member: one is inside a match
where the manual registration above it in the query's place is, and nowhere when none
is, as its folder was before it was registered. A query that lists them takes one with
a manual registration above it in the query's place as no match of its own, unless the
filter selects it for its registration method (`deferred`): it is inside a match where
that registration's objects are, and is a `Deferred` member, which counts as a path and
adds nothing. A path is listed when it or a registered path below it owns an object, so
an empty folder, or one whose files all belong to a deeper registration, keeps a
measured zero.
[storedGroupOwn](../../internal/sqlite/query_paths.go) ·
[PriceGroupFigures](../../internal/storage/path_query.go) ·
[TestGroupedTotalsFromStoredFigures](../../internal/service/stored_usage_test.go)

| Condition | Contribution |
|---|---|
| Stored figures not counted for the inventory in use and the paths registered now | Add nothing; count the path as uncounted. Run an inventory count. |
| A path registered with no own figures under complete ones | Add nothing. Its files add under the nearest path above with own figures (its holder): count the path as counted above where the holder adds in the group, and as uncounted otherwise (`holderAdds`). |
| A class counted at another minimum than the Bucket's rate card has now | Add nothing for any path of the storage; count each as uncounted (`PriceGroupFigures`). Run an inventory count. |
| Observation is newer than the listing end and independent of the inventory | Set the path's figure aside and count it as truncated. A figure written into this inventory still belongs to it. |
| Path registered, or relinked, after the listing ended, never observed and unlisted | Count it as unobserved, on a Bucket as on a Filesystem: nothing says what it holds. A refresh reads it. A listed path owning zero files, and one registered before the listing ended, contribute zero. |

An unlisted member, a path inside a match, counts in the counts of paths of its value
only where its own figures are not whole: a Bucket path that adds counts in
`allocation_unknown_count` only when the list shows it.

A listing that left something out truncates every path's figure.
[TestQueryGroupsFromSelectedInventory](../../internal/service/inventory_group_test.go) ·
[TestQueryGroupsFromATruncatedInventoryAreTruncated](../../internal/service/inventory_group_marks_test.go)

## A Filesystem with an inventory in use

`inventoryInUse` gives a Filesystem's selection its handle, binding and every path
registered in the snapshot, each a possible owner of a file, and the paths whose
figures it wants: the members and the paths inside them (`insideRule`).
`ReadGroupInventories` reads the listing (`ReadGroupOwn`), taking a turn among the
reads of a read-only server. `groupListing` marks matching ancestors as listed before
awarding ownership, so an empty folder keeps a measured zero. For a linked file it
chooses the deepest registration containing a name, ties broken by listing key bytes,
as a usage report does ([PreferOwner](../../internal/usage/links.go)), and past the
cap of names it refuses with `multi_name_limit`.
[Listing walk](../../internal/service/inventory_group.go) ·
[TestQueryGroupsFilesystemFromItsInventory](../../internal/service/filesystem_group_test.go) ·
[TestHardLinkOwnerMatchesUsage](../../internal/service/inventory_group_links_test.go)

## A storage with no inventory in use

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
observations, and nothing is priced.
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
columns keeps its condition, so it admits no GroupOnly member.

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
