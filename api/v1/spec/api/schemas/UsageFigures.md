# UsageFigures: rules

## kind

`directory` for a folder of a Filesystem, and always for
its root. `file`, `symlink` or `other` for an entry of a
Filesystem that is no folder: nothing is under it and no
`Measure` counts the entry itself, so every count and size
of every `Measure` of this usage is 0. `object` for an
object of a Bucket at exactly the path, a key that does not
end in `/`: nothing is under it: each `Measure` has
`file_count` and `size_bytes` of 0 and `allocated_bytes`
of null, but for the `subtree` of the one item of
`classes`, which counts the object itself, and the
`estimated_storage_cost` of the usage and of that item
is the object's own. `prefix` for a key prefix of a Bucket
that at least one key begins with, and always for its root.
For a Filesystem, null when the inventory has no entry at
the path. A Bucket path other than the root that does not
end in `/` names one object, unless it is read as its key
prefix ([*A Bucket path without its final
slash*](../wire-rules.md#a-bucket-path-without-its-final-slash)):
`kind` is null when no object has exactly that key. A Bucket
path ending in `/` and the root are read by key prefix. If
no key begins with the prefix, `kind` is null except at the
root and at a path above the prefix of the inventory in use
(`Storage.inventory_id`), which is `prefix` (`directory`
for a Filesystem: the null for no entry at the path
likewise does not apply there). It is read with
`coverage`: where that is `full`, null says that the
storage had no such path when it was listed; where it is
`truncated`, null says only that the listing does not have
the path, which may be in what the listing left out.

## coverage

A Filesystem's usage read from an inventory whose only
shortfall is unread entries it records the place of
(`InventoryResult`, *coverage*) has the coverage its own scope
gives it: `truncated` only when one of those entries lies at or
under the path, or the path under one, and `full` otherwise. A
machine's usage keeps the coverage of its inputs.

Two other answers have
another coverage than their inventory. One is that of a path above
the prefix of an imported listing of one prefix, which is
`truncated` without `unread_entries_only` whatever that
listing's own coverage, since the listing has only a part
of what is under the path (`commitInventory`, *Read usage above the
prefix* in spec/api/commitInventory-prefix.md). The other is
an answer that leaves out an entry at or under the path
because the listing cannot identify it: an entry whose kind
the listing did not read, or a file without the link count,
or with several links without the device and inode, that
tell its names apart. Such an entry is in no `Measure` and no
part but `kinds`, which counts it by its kind, one whose kind
was not read as `other`, and the answer
is `truncated` without `unread_entries_only` whatever the
inventory's coverage, as a refresh truncates for it. A
machine's usage does the same for such an entry of any of
its `inputs`. A
machine's usage
reads several inventories, those of its `inputs`, and its
coverage is of them all: `truncated` when the listing of any
one of them is, and also when one of them is an imported
listing of one prefix, which has only a part of its
Filesystem, though that listing's own coverage is `full`
(`commitInventory`, *Count one folder of a machine* in
spec/api/commitInventory-prefix.md).
It says nothing of a Filesystem that is not
among the inputs: one the usage could not count at all is
named in `uncounted_filesystems`, adds no figure, and leaves
`coverage` as the inputs make it. So `full` beside a
non-empty `uncounted_filesystems` says that what was read
was read whole, and not that the folder was.

## subtree

When a Filesystem
inventory records space on disk for the Filesystem's root
folder, each `Measure` that holds the folder includes its
space in `allocated_bytes`. This applies to `subtree` at
the root and to a machine's usage at the place of
each of its `inputs` under its folder. If a measure holds
the folder where the listing starts and has no recorded
space on disk for it, the measure leaves it out of
`allocated_bytes` and counts it in `unmeasured_entries`.

## largest

**Which items.** The first item is the path itself, when
`kind` is `directory` or `prefix`; for every other `kind`,
and where it is null, the list is empty. After it comes every
folder or key prefix and every file or object under the path
whose bytes are above 0 and at least 0.5 % of the usage's
own (200 times the one is no less than the other), and
nothing else. The bytes are a Bucket's `subtree.size_bytes`
and a Filesystem's space on disk, `subtree.allocated_bytes`:
where that is null, the part of it that is known, an entry
whose blocks are unknown adding nothing, so a file whose
space on disk is unknown is no item. That part is above 0
only above the prefix of an imported listing of one prefix,
where a set that holds no file of the listing has a null
`allocated_bytes` whatever its folders take
([*Read usage above the prefix*](../commitInventory-prefix.md#read-usage-above-the-prefix)).
A folder or key
prefix holds no less than what is inside it, so the one that
an item is directly inside is an item too: every item but
the first is directly inside another item of the list. Where
the usage's own bytes, the known part where they are null,
are 0 no share can be worked out, and the path itself is the
only item.

**What is no item.** A key that is an object and also a
prefix of other keys is one item, `object_and_prefix`, with
the `subtree` of the prefix, and never two items at one path.
A `symlink` or `other` entry of a Filesystem is no item.
Neither is an entry whose path is not valid UTF-8, which has
no path to give, nor anything under it. What is no item is
counted all the same in the `subtree` and the `entry_count`
of the items it is inside.

**How many.** The items of a Bucket at one level share no
object, so at most 200 of them are at any one level under
the path, whatever the Bucket holds. In a Filesystem a file
with several hard links counts once within each folder that
holds a name of it (`SubtreeFacts.file_count`), so folders
that share such files can each be an item, and a level can
then have more. The file itself is one item, under the first
of its names in the order of the listing's keys, comparing
bytes.

**In what order.** After the first, by the same bytes, the
largest first, and items equal in it in the order of
their paths, comparing bytes: an item is after the one it is
inside. `sort` does not order the list and `depth` does not
bound it.

## Related rules

- [Storage.inventory_id](Storage.md#inventory_id)
- [Read usage above the prefix](../commitInventory-prefix.md#read-usage-above-the-prefix)
- [Count one folder of a machine](../commitInventory-prefix.md#count-one-folder-of-a-machine)
