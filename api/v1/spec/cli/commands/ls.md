# varve ls: rules

The rows are the folder's contents. Here and in the guide, *contents* is the one term for what `ls` prints and [`listEntries`](../../api/listEntries.md) answers.
The first column is headed `NAME`.

## Refresh before reading

`--refresh` refreshes the target and reads from the updated
inventory in use. See [Refresh before an inventory read](../one-command-one-operation.md#refresh-before-an-inventory-read).

At the root, offer `varve inventory create STORAGE`. With
`--live`, `--max-duration`, no inventory in use, an inventory that is not `refreshable`
or a refresh that leaves something out or cannot update the inventory,
refuse and offer the same read with `--live` where that read is supported.
With live listing off, offer `varve storage edit STORAGE --live-listing`.
For a disk on another machine, direct the live read to that machine.

## Choose the source

With an inventory in use and without `--live`, the CLI sends no `source`.
For storage without an inventory in use, the CLI sends `source: live`, except through a read-only server, for a Filesystem of another machine than the record's, and for a Bucket read on the client, where it sends no `source` and the server answers `INVENTORY_REQUIRED`. With `--live`, it sends `source: live` for either storage, except for a Bucket read on the client, which the command refuses before any call.
The [live source requirements](../the-inventory-first-and-live-by-name.md#choose-the-source) apply to both automatic and explicit live reads.

Without `--live`, an unreadable inventory in use gives `INVENTORY_NOT_USABLE` without a live retry.

## List from an imported prefix

Without `--live`, use the following rules when the inventory in use is an imported listing of one prefix.
See [*What is read while it is in use*](../../api/commitInventory-prefix.md#what-is-read-while-it-is-in-use) for `commitInventory`.

| TARGET without a live read, with that one-prefix inventory in use | Contents or failure |
|---|---|
| At or under the prefix | List the TARGET as from any inventory. |
| Above the prefix, including the root | Print one row for the folder or key prefix that leads to the imported prefix. |
| Any TARGET outside the prefix that is not its ancestor | Fail with `INVENTORY_NOT_USABLE`, reason `outside_prefix`, exit 1. |

For a TARGET above the imported prefix, use the listing's figures when the row is the prefix itself. Mark each such figure as a lower bound (`≥`).
When that row is above the prefix, its `subtree` is null.
Print `—` in FILES, ON DISK for a Filesystem or SIZE for a Bucket, and MODIFIED for that row above the prefix.
For a TARGET above the imported prefix, print the warning `the listing is not complete` and make up no other row.

On the outside-prefix refusal, print nothing on standard output ([`errors`](../../../cli/errors/INVENTORY_NOT_USABLE.yaml)).
For an `outside_prefix` refusal on a Filesystem of the server's machine with live listing enabled, offer the same command with `--live` in the error text.
For `outside_prefix`, print no table and do not report `no such path in the inventory`.

## Identify the source

With `table` or `wide`, standard output begins with the [source line](../output-terminal.md#source-lines).

| Source in the answer's `listing` (the joined body's with --all) | Source line for table or wide output |
|---|---|
| `listing.source` is `inventory` | Print `Inventory as of ` followed by `listing.observed_at` as a time and its age. |
| The source is `live` | Print `Listed live at HH:MM UTC · one level`. |

For an empty folder listing, table and wide print the source line and no other on standard output.

## Show what a live read returned

On a live read the table is a live table, and it holds what that one read gave and nothing else.
A file or an object has its own length and time, as the live read gave them.
The live read covers one level, so it has no total for a folder or a key prefix.

| Storage of a live row of kind `directory`, `prefix` or `object_and_prefix` | Cells that show `—` | Additional such cell in `wide` |
|---|---|---|
| Filesystem | FILES, ON DISK, MODIFIED | SIZE |
| Bucket | FILES, SIZE, MODIFIED | ON DISK |

No recorded figure goes in those cells, whether from the inventory in use or from a registered path's observation at that address (`registration.observation`).
Do not use those recorded figures to order the live rows. Keep the operation's order.
REGISTERED is no such figure.

| Rows shown in a live `table` or `wide` answer | Line to print once after the source line |
|---|---|
| Filesystem with at least one `directory` row | `For folder totals: varve du TARGET` |
| S3 or GCS with a prefix row, no inventory in use and no change from the Bucket's recorded access mode | `For folder totals: varve du TARGET` |
| Unrecorded public S3 or GCS Bucket with a prefix row | `For prefix totals: varve du --anonymous URI` |
| Unrecorded public Azure container with a prefix row | `For prefix totals in a flat namespace: varve du --anonymous URI` |
| Any other Bucket with a prefix row | `Folder totals in ls come from a saved listing.` |

A Bucket prefix row has kind `prefix` or `object_and_prefix`.

## Report warnings

Each of the page's `warnings` is a warning.
A `listing.coverage` of `truncated` gives the warning `the listing is not complete`, subject to the unread-entries rule.
With `listing.unread_entries_only`, print the [unread-entries note](../output-coverage.md#unread-entries) in place of that warning and of the warning of `unread_entries`.
With --all, apply these rules to the [joined body](../output-formats.md#pages-joined), reporting each resulting warning or note once.

## Report observations newer than the inventory

For `table` and `wide` answers read from the inventory in use, the note below reports qualifying paths.
A registered path qualifies if it lies in the answer's scope and its stored observation meets both conditions.
The observation must be newer than that inventory, by [`current_through`](../../api/schemas/InventoryResult.md#current_through), and must not name that inventory ([`Observation.inventory_id`](../../../openapi/components/schemas/Observation.yaml)).
Leave out a path that carries a tag of its own (`Path.tags`) whose key starts with `varve.`, a key only Varve writes ([*Varve's own paths*](../../api/wire-rules.md#varves-own-paths)).
A path below one of them that carries no such tag of its own counts, though it inherits one.

When a path qualifies, print one note after the table and after every other note.
For multiple paths, print `note: N registered paths here were measured after this inventory (P1, P2, P3, …); it does not have their newer figures`.
For one path, print `note: 1 registered path here was measured after this inventory (P1); it does not have its newer figure`.
Write N as a count. Name at most three qualifying paths, in path order.
Use relative paths under the asked folder and a TARGET otherwise.
Append `…` when there are more.

Give the steps `for the newer figure: varve show TARGET` (TARGET the first path) and `to list SLUG again: varve inventory create SLUG`.
`tsv` and JSON print no such note.

## Print a listing stopped by its deadline

`--max-duration` needs `--live` or `--anonymous`. A refresh requires a full read.
A page that the deadline stopped has no rows ([`listEntries`](../../api/listEntries.md)).
With `--all`, keep the rows of the pages before it in every format ([*Pages joined*](../output-formats.md#pages-joined)).
The exit code is 0 in every case of a stopped page.

| Rows or body when the live deadline stopped a page | Without `--all` | With `--all` |
|---|---|---|
| `table` or `wide` | Print the source line with no row under it. | Print the kept rows under the source line. |
| `tsv` | Print the [header row](../output-columns.md#tsv). | Print the kept rows under the header. |
| `-o json` | Print the stopped page. | Print the joined body with the kept rows in `items`. |

For a deadline-stopped `--all` listing in `table` or `wide`, apply the [folder totals hint](#show-what-a-live-read-returned) to the kept rows.
With or without `--all`, table and wide print the warning `the listing is not complete` on standard error for a stopped page.

With `tsv` or `json`, print no source line, folder totals hint or warning ([source lines](../output-terminal.md#source-lines)).
In JSON, the `listing.coverage` of `truncated` and the `warnings` say the listing is not complete.
Standard error is empty whenever the operation answered in JSON ([*JSON is the wire shape*](../output-formats.md#json-is-the-wire-shape), [*A failure in JSON*](../output-formats.md#a-failure-in-json)).

## Report credentials sent to an HTTP endpoint

When the command sends a Bucket's credentials to an endpoint whose scheme is `http`, table and wide print the [`storage add` note](storage-add.md) for that Bucket.
Use the same words and the same step (`storage add`).
Print the note on standard error once for the endpoint in a run of varve, whether or not the command failed.

The command sends credentials only when a live read was made or tried.
With `--live`, the answer's `listing.source` is `live` or the read failed, as with `STORAGE_UNREACHABLE`.
With `--refresh`, apply [the credential rules for `refresh`](refresh.md#report-credentials-sent-over-http) to the refresh receipt.
Never print the note when the Bucket is asked nothing.
When reading the inventory in use, `ls` sends no request to the Bucket.
The command asks nothing of the Bucket when the operation refuses it before any read.
Examples are `INVENTORY_REQUIRED` on an inventory request with no inventory in use, and that refusal with `--live` on a Bucket whose live listing is off.

With --anonymous, or for a Bucket added with it, the command sends no credentials. Omit the note.
With `-o json` or `tsv`, omit the note.

## Sort the contents

Of the words `--sort` takes, `registered` is when the path was registered (`registered_at`).
An entry that is no registered path has no such time and is last, either way round.

`issue` is the entry's `issue`: an entry with none is last, either way round.
`varve ls work: --sort issue` sends `sort=issue`.

`size` orders entries by the figure they are shown by: space on disk in a Filesystem and length in a Bucket.
`on_disk` is space on disk alone: a Bucket's entries have none and are last, either way round.
`file_size` is the length (`size_bytes`).

`tags` compares the tags that apply (`effective_tags`), inherited ones included, by the rule of [`EntrySort`](../../api/schemas/EntrySort.md).
Compare tag by tag in key order, the key and then the value.
Put entries with no tag last, either way round.
Order rows with the same tags by their names.

## The sort flag

Follow the [sort rules](#sort-the-contents) and send the word as `sort`: [`EntrySort`](../../api/schemas/EntrySort.md) takes the words `--sort` takes.

## Sort a large Bucket level

A Bucket's level read from the inventory in use is ordered by anything but name, or by name with `--reverse`, only when it holds at most 100,000,000 objects, 5,000,000 on a read-only server, and has at most 1,000,000 entries, 40,000 on a read-only server ([`listEntries`](../../api/listEntries.md#how-a-page-of-a-buckets-inventory-is-sized)).
For a larger level the operation answers `SORT_READ_LIMIT`: print nothing on standard output and exit 1.
In text output print, TARGET as it was typed and N the count from `limit_entries` for entries and from `limit_files` for files:

| `reason` | Sentence |
|---|---|
| `entries` | `error: TARGET has more than N entries, too many to sort by anything but name` |
| `files` | `error: TARGET holds more than N files, too many to sum its entries for a sort` |
| Any other, or none, with `limit_files` | `error: TARGET holds more than N files, too many to sort by anything but name` |
| Any other, or none, with `limit_entries` alone | `error: TARGET has more than N entries, too many to sort by anything but name` |
| Any other, or none, with neither | `error: TARGET is too large to sort by anything but name` |

Give the step `to list it by name: varve ls TARGET`.
For `files` with `--sort` `size`, `file_size` or `files`, FIELD the word given, ask `getUsage` of TARGET at depth 1 in that order.
Where it answers with the level's folders, not `totals_only`, as the level's stored totals do where it is analyzed, give the step `to see its folders in that order: varve du --sort FIELD TARGET` after it.
Where it is refused with `USAGE_READ_LIMIT` and the reason `not_analyzed`, give `to store its totals: varve inventory analyze STORAGE` instead, and for `not_registered` the steps of that refusal, `to store its totals: varve inventory analyze STORAGE` and `if it still has none: varve register slug:path`, slug:path the level, as an analysis of a truncated inventory registers no folder by its objects; none of them on a read-only server.

## Report key prefixes not summed

A key prefix whose `subtree` is null on a page of a Bucket's inventory shows `—` in FILES, SIZE and MODIFIED.
For the page's warning `not_summed`, print in `table` and `wide` `note: N key prefixes here are not summed: too large to sum for a listing`, for one `1 key prefix here is not summed`, with the step `to sum one: varve du TARGET`, TARGET the first such key prefix of the rows.
Print it in place of the warning; `tsv` and JSON print no such note.

## The KIND column

Print `kind` as the answer has it, but for a folder marker of kind `object`, whose KIND is `marker` in `table` and `wide`.
A folder marker is an object whose key, `path` or else `raw_key`, ends in `/` and whose `entry.size_bytes` is 0.
Tools that write to a Bucket leave one to stand for a folder. TSV and JSON give `kind` as the answer has it.

## Report folder markers

FILES counts a folder marker as the object it is.
With `table` and `wide`, count the rows whose own key is a folder marker: one of kind `object`, and an `object_and_prefix` with a `subtree`.
When FILES is shown and the count N is above 0, print `note: N folder markers listed here are counted in FILES`. For one, use `1 folder marker` and `is`.
A row's FILES can count folder markers below it, which the page does not show: [`du`](du.md#report-folder-markers-counted-as-files) counts them.

The inventory in use lists no row under a Bucket key prefix other than the root only when an object has that key and no key is under it: `listEntries` answers an empty page for it, where it refuses a key prefix with no key at all as `not_in_inventory` and a path that names only an object as `not_a_folder` ([`listEntries`](../../api/listEntries.md#a-path-that-is-a-file-or-an-object)).
For such an answer with `coverage` `full`, print `note: slug:path is an object with no key under it`.
Give the step `to see it in its folder: varve ls ` and the key prefix above as a TARGET.
`tsv` and JSON print neither note.

## The FILES column

Use the [file-count mapping](../output-columns.md#tsv) in both table and TSV: one for a file or object, otherwise subtree.file_count.
The single-file count is derived and has no JSON member. In the table, print `—` when the listing has no count, including every [live folder or prefix](#show-what-a-live-read-returned).

## The SIZE column

Use the [single-figure headings](../output-human.md#read-a-byte-figure).

| Storage | Entry | Other kinds |
|---|---|---|
| Filesystem, headed ON DISK | For a file use entry.allocated_bytes. | Use subtree.allocated_bytes. |
| Bucket, headed SIZE | For an object use entry.size_bytes. | Use subtree.size_bytes. |

[Live folders and prefixes](#show-what-a-live-read-returned) show `—`. In TSV, `size_bytes` gives the size.

## The MODIFIED column

Read entry.last_modified_at or subtree.last_modified_at using the [SIZE selection](#the-size-column).
[Live folders and prefixes](#show-what-a-live-read-returned) show `—`.

## The REGISTERED column

Read registration.registered_at from the record for a registered entry. Leave the cell empty for any other entry. This time is independent of storage measurements.
An automatic registration (`registration.registration_method` other than `manual`) is hidden ([*Automatic registrations*](../../api/wire-rules.md#automatic-registrations)): `listEntries` gives it a null `registration`, and its cell is empty, `\N` in `tsv`, unless `--include-automatic` is given, which sends `include_automatic`. JSON prints the answer as it is.

## The ON DISK column

Apply the [two-figure headings](../output-human.md#read-both-byte-figures) and [SIZE selection](#the-size-column) for entry versus subtree.
For a Filesystem, head the column SIZE and use entry.size_bytes or subtree.size_bytes.
For a Bucket, use entry.allocated_bytes or subtree.allocated_bytes. [Live folders and prefixes](#show-what-a-live-read-returned) show `—`.
In TSV, `allocated_bytes` gives space on disk.

## The UNSIZED column

Read subtree.unsized_files. Without a `subtree`, use the [TSV null `\N`](../output-columns.md#encode-a-tsv-value).

## The UNMEASURED column

Read subtree.unmeasured_entries. Without a `subtree`, use the [TSV null `\N`](../output-columns.md#encode-a-tsv-value).

## The PATH column

Use the [TSV null `\N`](../output-columns.md#encode-a-tsv-value) when the name is not UTF-8.

## The TARGET argument

Send the storage and `path` for one level of its contents.
