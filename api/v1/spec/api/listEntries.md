# listEntries: rules

The operation lists one level.

## Which source

Without `source` the listing is read from the inventory in use, as with `source: inventory`.
For either inventory request, refuse a storage with no inventory in use with `INVENTORY_REQUIRED` and the reason `no_inventory`.
On that refusal the request reads no storage: it opens no folder and asks no provider anything, whatever the storage is, a Filesystem on the server's own disk included.

Read the storage itself only for an explicit `source: live`.
Never answer from the other source: a missing inventory is never made up for by a live read.
A refused or failed live read never falls back to the inventory (`Storage.live_listing`, [*Live or the inventory*](schemas/Storage.md#live_listing)).
The CLI explicitly selects live when no inventory is in use.
A live listing reads the one level asked for and records nothing. It writes no observation and changes no registered path's figures.

For a successful live Filesystem answer from `listEntries`, `getUsage` or `getPathPatterns`, the optional `Varve-Suggested-Inventory` header can name an available completed inventory.
Selecting the suggested inventory requires a separate operation.

## One source for every figure

The figures of an entry are those of the listing that answered and of no other read.
A live listing has the length and time of a file or object, and no total for a folder or key prefix.
`subtree` is null in every entry of a live page (`Entry.subtree`).
Never fill it from the inventory in use or from a registered path's observation at that address.
On a live page, `sort` orders entries by what the live read gave (`EntrySort`).

`registration` identifies a registered path and holds the path as the record has it, including its own `observation`.
That observation belongs to the path, describes its own read at its own time and supplies no figure of the listing,
but for one: on a page of a Bucket's inventory, a registered key prefix's `subtree` is its observation's totals when the observation is of the inventory version the page reads (*How a page of a Bucket's inventory is sized*). Those are the totals that inventory has at the path.

## Pages

Order entries over the whole level (`EntrySort`). A cursor marks a place in that order.
The cursor does not keep a listing. The next page holds the entries that sort after the last entry of the page before.

From an inventory the level is the same at every page, so the pages together are the level, each entry once;
a cursor issued while another inventory was in use, or the same inventory at another version
(its `manifest_digest`, which a refresh of a folder or prefix written into it changes), is refused with `INVALID_CURSOR`.
A cursor of a Bucket's page, from its inventory or live, holds only while the server that issued it runs: after a restart it is refused with `INVALID_CURSOR`.

A live listing reads the level anew for every page, and to its end.
The first page costs what reading the whole level costs, whatever `limit` is.
Each page comes from the level at that page's own read (`listing.observed_at`).

An entry that was there at every live read, with the same value in the field of the sort, is on one page and only one.
An entry that came or went between two live reads, or whose value in that field changed, may be on no page or on two.
Ordered by `name`, no entry is ever on two live pages.
Nothing more is promised of a live listing in pages: for a level that is large, slow to read or changing, the listing to page through is an inventory's.

## How a page of a Bucket's inventory is sized

A page of a Bucket's level read from its inventory answers in about the same time however many objects the level holds.

Ordered by `name` ascending, the default, the page is read alone: the names of the level's entries from the cursor's place on, each key prefix stepped over with one seek, and no other object of the level.
The pages are those of the whole level in that order, each entry once, as for any inventory.
`total` is set only on a first page, and null on every other page: on one that holds the whole level, and on one of a level of at most 10,000 entries, whose names after the page it counts, each key prefix stepped over with one seek. A larger level has a null `total`.

Each key prefix of the page, `prefix` or `object_and_prefix`, gets its `subtree` in the first way of these that applies:

1. A registered path whose `observation` is of the inventory version the page reads, read from it or written into it by a refresh, gives that observation's totals. Nothing under it is read, unless the Bucket is priced, its observation counts no file of unknown length and the next way gives it no estimate: it is then summed as the third way sums, for its estimate, and keeps these totals where it is not.
2. Where the level is the root or a registered path and the storage has stored totals of the inventory version the page reads and the paths registered now (`analyzeInventory`), a key prefix the level's stored totals name among its child folders gives those figures. Nothing under it is read. A key prefix they do not name, as where they name the leading folders alone, falls to the next way.
3. A key prefix under which the inventory holds at most 1,000,000 objects, as where its keys lie in the inventory shows without reading them, is summed from the inventory, the smallest first. The counts of the key prefixes with an object at their own key, which tell an object alone from an object and a key prefix, are read first, within 2 seconds of their own; a prefix not counted in them is an object and a key prefix, not summed. The other counts and the sums stop 2 seconds after those. What comes before them, the page's entries, the objects at its key prefixes' own keys and the record's figures, is bounded by the page's limit on entries and the seeks of the inventory's index, not by a time; the caller's deadline bounds the whole page.
4. Any other key prefix, one the page did not count or sum in those 2 seconds included, has a null `subtree`, and the page's warning `not_summed` counts it. It is never given a part of its totals or an estimate. `getUsage` at its `path` sums it.

The first two ways read the record once for the page.
The page and its prefixes' totals are of one inventory version: the one the request found in use, also when another is put in use meanwhile. Where that version was removed since, the inventory having moved to a later one, a first page may be read again at the version in use, and a continuation is refused.

A key prefix summed from the inventory has its `estimated_storage_cost`, and so has one given by its level's stored totals where they split it by storage class at the class minimums of the page's `pricing`, a registered path given its observation's totals included; one given by its observation that neither gives an estimate, or not summed, has none.

Ordered by any other field, or by `name` descending, the page needs every entry's figures, which sums every object of the level, as a usage report of the level reads them (`getUsage`).
When the level holds more than 100,000,000 files, 5,000,000 on a read-only server ([`Server`](schemas/Server.md#a-read-only-server)), as where its keys lie in the inventory shows without reading them, refuse the request with `SORT_READ_LIMIT`, status 422, with `details` `{"field":"sort","limit_files":100000000,"reason":"files"}`, `limit_files` that server's limit.
When it has more than 1,000,000 entries directly in it, 40,000 on a read-only server, counted by reading its entries in name order up to that many, refuse it with `details` `{"field":"sort","limit_entries":1000000,"reason":"entries"}`, `limit_entries` that server's limit.
A level whose keys the inventory does not place has its entries counted alone. Either refusal answers no page, and its `details` also name in `path` the level it answered for ([*A Bucket path without its final slash*](wire-rules.md#a-bucket-path-without-its-final-slash)).
A smaller level is read whole, ordered and paged as any other, and each of its key prefixes is summed.

A level above the prefix of an imported listing of one prefix holds one entry, which is sized by the same rules in any order.
A live listing, and a Filesystem's level, are read as the rest of this page says.

## A level of an Azure container, live

The lister must be able to enumerate the level in the order of the keys' bytes, and Azure does not list a level in that order.
Once enumerated, the level is sorted and paged by `EntrySort`, as any other is.
A level that one answer of Azure holds whole is put in the order of the keys' bytes by the lister; an answer holds at most 5,000 entries, and Azure may end one sooner.

A level that takes more than one answer is enumerated only as far as Azure's own order is that order: where it is not, the request is refused with `STORAGE_NOT_LISTABLE` and answers no page, since no page of such a level can be vouched for, and no entry is left out or given twice in silence.
In a storage account with a flat namespace that takes two names that differ first at a character from U+E000 to U+FFFF in one and a character at or above U+10000 in the other, which is rare.

In an account with a hierarchical namespace (Data Lake Storage Gen2), a level that contains a directory and takes more than one answer of Azure is refused with `STORAGE_NOT_LISTABLE`, whatever its entry count.
A level that holds a blob marked as a directory, in an account whose namespace the lister cannot tell, is refused with `STORAGE_NOT_LISTABLE` too, even when one answer holds it: the lister cannot say whether that blob is an object or a directory.
A level of a flat namespace that is refused is listed from an inventory, which is what a request without `source` reads.

## An S3 directory bucket, live

The lister does not read an S3 directory bucket (S3 Express One Zone), whose keys are not listed in the order of their bytes: a live listing of any level of one is refused with `STORAGE_NOT_LISTABLE` (`refreshPath`, [*What the lister does not read*](refreshPath-buckets.md#what-the-lister-does-not-read)).

## A Bucket the server has no lister for, live

A live listing of any level of a Bucket whose protocol, or one of whose stored settings, this server does not know is refused with `STORAGE_NOT_LISTABLE` (`refreshPath`, [*What the lister does not read*](refreshPath-buckets.md#what-the-lister-does-not-read)).

## A path that is a file or an object

A level is listed inside a folder or under a key prefix.
If the answering listing has a file or an object at `path` and no folder or key prefix there, refuse the request with `INVALID_PATH`, status 400.
The `details` give the `reason` `not_a_folder` beside `path`:
`{"code":"INVALID_PATH","details":{"path":"special/dense-3MB.bin","reason":"not_a_folder"}}`.
A client that asked for the contents can tell the address exists and is no folder. It can show the file instead.

A Bucket path ending in `/` whose one key is that path itself, an object at its own key with no key under it, is a key prefix and not refused so.
Read from an inventory, its page lists nothing, with `total` 0.

## A path the inventory does not have

If the inventory that answers has nothing at `path`, no folder or key prefix and no file or object, refuse the request with `INVALID_PATH`, status 400.
The `details` give the `reason` `not_in_inventory` beside `path`:
`{"code":"INVALID_PATH","details":{"path":"disk/delta","reason":"not_in_inventory"}}`.
A client can tell from it that it is the inventory that lacks the path, which the storage may hold all the same.
For an inventory of one prefix, see [which paths it can answer](#an-imported-listing-of-one-prefix-in-use).

**Live listings.** A live listing of a Filesystem that finds nothing at the path is refused with `INVALID_PATH` and no `reason`, and a live listing of a Bucket answers an empty level for a key prefix no key begins with.
A live listing of a Filesystem at or below a folder that is on another filesystem is refused with `INVALID_PATH` and the `reason` `nested_mount`: what is there is no part of this Filesystem.

**Error details.** No `INVALID_PATH` of this operation has a `reason` but these three, `not_a_folder`, `not_in_inventory` and `nested_mount`.

**A cursor with a key.** A cursor given with a Bucket path that names a key, and not a key prefix, is refused with `INVALID_CURSOR`: no page of a key is issued, so the cursor was issued for the key prefix that path once named ([*A Bucket path without its final slash*](wire-rules.md#a-bucket-path-without-its-final-slash)).

## An imported listing of one prefix in use

The inventory that answers may list one folder or key prefix and not the whole storage. See the full rule in `commitInventory`, [*What is read while it is in use*](commitInventory-prefix.md#what-is-read-while-it-is-in-use).

| Requested path, when the inventory that answers is an imported listing of one prefix | Answer |
|---|---|
| At or under the prefix | List the level as from any inventory. |
| Above the prefix | Return the one entry that leads to it, a null `total` and a `listing.coverage` of `truncated`. |
| Any other path (neither at, under nor above the prefix) | Refuse with `INVENTORY_NOT_USABLE` and the reason `outside_prefix`. Never answer as an empty level or as `not_in_inventory`. |
