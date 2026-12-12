# A listing of one prefix, imported

A listing can cover one Filesystem folder and all under it, or one Bucket key prefix and every key under it.
The server imports such a listing with that folder or key prefix in `scope_prefix`. It never treats the listing as covering the whole storage.
That field is null for a listing of the whole storage and for no other.
Importing one prefix is experimental, as `scope_prefix` is. How it is put in use is in [*Its use*](importInventory-record.md#its-use), and what is read while it is in use is in [*What is read while it is in use*](importInventory-reads.md#what-is-read-while-it-is-in-use).

## Interpret the keys of a Filesystem folder

Swath writes a folder listing in one of two ways. The root and prefix determine how to read its keys.

| Filesystem listing | Keys | Path in the Filesystem |
|---|---|---|
| Root at the listed folder under the Filesystem's `path` (`/mnt/work/lab`), no prefix | Relative to that folder, as in `sub/a` | Use the folder's internal path (`lab`) as the prefix. The entry `sub/a` denotes `lab/sub/a`. |
| Root at the Filesystem's `path` (`/mnt/work`), prefix naming the folder (`lab/`) | Relative to the Filesystem root, as in `lab/sub/a` | The prefix names the folder (`lab`). Use the entry's path as it stands. |

After the root passes the storage identity check, refuse a listing with both a root under the `path` and a prefix (`scoped`).
The server never rewrites the listing files. On every later read, the manifest selects the row for interpreting its keys. That row must agree with the recorded `scope_prefix`.

A listing written in the first way has no entry for the folder itself, the folder being its root, so the space the folder's own directory takes is not recorded.
That entry is one unmeasured entry ([`Measure`, *A sum of what is known*](schemas/Measure.md)), even where the manifest records the space of the listing's root directory.
In the receipt (`result`), in the folder's own `subtree` when it is read at the folder, and where the folder is returned as an entry, `allocated_bytes` is the sum of the space on disk the listing records, null when it records space on disk for no entry.
`unmeasured_entries` counts the folder's own entry and every listed entry whose space on disk is not recorded.
In usage above the folder the coverage is `truncated` ([*Read usage above the prefix*](importInventory-reads.md#read-usage-above-the-prefix)).
A `Measure` there that counts no file of the listing has a null `file_count` and null sizes, and both its counts are 0.
In one that counts a file, a size above 0 is a lower bound, which `varve du` marks with `≥`, and a size of 0 is null.
Its `unmeasured_entries` counts every entry of its set whose space on disk is not recorded, and the folder's own entry only when the set holds the folder, as the `subtree` of the folder or of a folder above it does.

## Place the Filesystem folder

To place the folder, the server checks every component from the Filesystem's root down to the folder.
Each must be a directory on the Filesystem's device, reached without following a symbolic link.
`scope_prefix` is the folder's path inside the Filesystem, in the spelling the disk returns. It is never the root.

Placement fails for a missing folder, a symbolic link, a folder behind one, a nondirectory, another device or a component the server cannot inspect.
Nor can the server place any folder of a Filesystem of another machine or of one that cannot be reached.

| Listing root when placement fails | Import refusal |
|---|---|
| Folder under the Filesystem's `path` | `other_storage`. Only placement can establish that this root belongs to the Filesystem. |
| The Filesystem's `path` itself, with a prefix naming the folder | `scoped`. The root identifies the storage. |

A listing whose root is a folder is held to the disk as well as to the spelling, since the same spelling is another folder on another machine: the device its entries record has to be the device of the folder as it was placed.
One none of whose entries records that device, as a listing of an empty folder, which records no device for any entry, is `other_storage`.

In whichever way it was written, a listing of one folder is recorded only with figures of the folder's device alone.
One that was not kept to one filesystem ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id), `not_one_filesystem`), and one in which an entry records another device than the folder's, in the first way beside entries that record the folder's, would count in its receipt what is on another device.
It is refused here (`scoped`) and nothing is recorded: a later refusal to put it in use would not correct a receipt that an import with `use: false` had recorded.

## Identify a Bucket prefix

Apply the [Bucket identity check](importInventory-checks.md#match-the-storage) (`other_storage`) as for a whole Bucket.
A listing that records a different partition or endpoint is never matched by name.
The listing's key prefix must be nonempty and end in `/`, as in `lab/`. The listing includes every key that begins with that prefix, including the key `lab/` itself.
`scope_prefix` is the prefix to the letter: no `/` is removed and none is merged, and it is never read as a path of a disk.

For a listing of this Bucket, each of these conditions gives `scoped`.

- The prefix does not end in `/`. Such a prefix would list `lab-old` with `lab`.
- The listing says it covers a part and gives an empty prefix.
- The listing's own source address contradicts the prefix.
