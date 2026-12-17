# One command, one operation

Each command calls the one operation its [entry](../../cli/commands/) names (`operation`), once.
Where the entry has `operation_when`, the command form selects the operation from that list.
This page gives the exceptions. There is no other.

## Reads that resolve what was typed

The CLI may call `getRecord`, `listStorage`, `getStorage`, `listMachines`, `getMachine`, `getCloudAccount`, `listCloudAccounts` and `getInventory` for the following purposes.
These reads change nothing.

Before its operation, a command may use these reads to turn a target, slug, name or ID into what the operation takes.

Before its operation, a command may also call `getPath` once for a target whose spelling on this machine's disk differs from the typed one. The call decides which spelling the command sends ([step 5](targets-local.md#follow-the-disks-spelling)).
To know whether such a target is on the record's own machine, `status`, whose one `getRecord` is its status view, calls `listMachineMounts` with `-` instead.

After its operation, a command may use these reads to print any of the following.

- A slug where the answer holds an ID.
- The words ` (this machine)` beside the record's own machine.
- The Filesystems under a folder that was tagged (`edit`).
- The step that would run in [a note on how to see what is in a folder](output-terminal.md#the-step-to-see-what-is-in-a-folder).
- The storage's current [retention policy after a waited inventory create](commands/inventory-create.md#retention-note).

## One read after a refusal

| Refusal and condition | What the command reads and why |
|---|---|
| `storage add` receives `STORAGE_CONFLICT` on a GCS location, unless it sent `--lookup-location` | Call `getStorage` to know whether the printed step would run ([`errors`, `STORAGE_CONFLICT`](../../cli/errors/STORAGE_CONFLICT.yaml)). |
| A command receives `INVENTORY_REQUIRED` with reason `no_inventory` | Call `getStorage`, and `getRecord` for the server's own machine, to print only the steps that would run ([`errors`, `INVENTORY_REQUIRED`](../../cli/errors/INVENTORY_REQUIRED.yaml)). |
| `du` drawing its view receives `USAGE_FILE_LIMIT` with reason `needs_files` or `many_folders`, or `INVALID_REQUEST` on `view` | Call `getUsage` again at depth 1 with no view, to print the folders the stored figures or a read hold ([`du`](commands/du.md#two-forms)). |
| `du` with `--depth` above 1, `--sort` other than `size` or `file_size`, `--query` or `--tag`, and not `-o tsv`, receives `USAGE_FILE_LIMIT` with reason `many_folders` | Call `getUsage` at depth 1 with none of them, to print the step of one level only where it answers ([`errors`, *The folder limit sentence*](errors-inventories.md#the-folder-limit-sentence)). |
| `ls --sort` `size`, `file_size` or `files` receives `SORT_ROW_LIMIT` with reason `objects` | Call `getUsage` at depth 1 in that order, to print the `du` step only where it answers ([`ls`](commands/ls.md#sort-a-large-bucket-level)). |
| `show` receives `PATH_NOT_REGISTERED` with non-null `details.nearest_registered_path` | Call `getPath` for that nearest registered path to print the tags the requested path inherits ([`errors`, `PATH_NOT_REGISTERED`](../../cli/errors/PATH_NOT_REGISTERED.yaml)). |
| `show` without `--include-automatic` receives `PATH_NOT_REGISTERED` for a path of a Bucket with an inventory in use | Call `getPath` again with `include_automatic`, to say that an inventory count keeps figures for an automatic registration there ([`show`](commands/show.md)). |
| `show` of a Bucket path that ends in no `/` receives `PATH_NOT_REGISTERED` without `details.folder_path` | Call `getPath` of `PATH/`, to print the step that shows the registered folder ([`show`](commands/show.md)). |

For a TARGET typed as a bare word shaped like a slug or ID that names no entry in the working directory, either refusal below triggers a read.

- The command receives `STORAGE_NOT_FOUND`.
- The word was placed in a Filesystem of the record and the command prints any other failure as text.

On either refusal, call `getStorage` for the word to learn whether a storage has it as its slug or ID.
See [the other spelling](targets-forms.md#suggest-the-other-spelling-after-a-refusal) and [`errors`, `STORAGE_NOT_FOUND`](../../cli/errors/STORAGE_NOT_FOUND.yaml).

## Reads that learn which path was meant

For a TARGET of a recorded Bucket whose path does not end in `/` ([*A Bucket path without its final slash*](targets-forms.md#a-bucket-path-without-its-final-slash)), these commands make one read to learn which path a read answers for.

With an inventory in use, the read is `listEntries` of `PATH` with `limit: 1`, whose answer or refusal names the path it read. A refusal as `not_a_folder` also says that the object is there. Without one, it is `getPath` of `PATH`, whose answer or `PATH_NOT_REGISTERED` names the path. A failure of the read leaves the TARGET as typed.

| Command | When |
|---|---|
| `register`, `edit` or `tag` with a value to set, and `refresh`, without `--exact` | Before the operation, which is then sent for the path the read named. |
| `--refresh` of `ls`, `du` and `summary` | Before the refresh, which is then of the path the read named. |
| `untag`, and `edit` with removals alone | After the operation, where it answered a null `registration`, to name `PATH/` in the note's step when the read named it. |

## The step that gives a path figures

Where `find --group-by` notes paths that add no figure of their own, and where `show`'s Cost line says a path has none, the command prints the one step that gives the path figures, where one does ([*The step that measures a path*](commands/find.md#the-step-that-measures-a-path)).
On a server that writes, it reads `getStorage` and `getInventory` for each Bucket the step is for, to know whether the Bucket is read live and what its inventory in use is.
`find --group-by` also asks `queryPaths`, after its operation:

- for the paths never refreshed, the first few such paths of each Bucket of its groups, and the `summary` of the paths at or under each, until one counts in `unobserved_count`, to name it in the step;
- for the paths with no figures, the `summary` of every path of each Bucket of its groups on the `partition` rule, to know whether none of its stored figures are counted, and, for such a Bucket, one path it matches registered after the listing of the inventory in use ended and never refreshed, or refreshed after it, which a count may leave with no figure.

`show` asks `queryPaths` too, after `getUsage`, where its Cost line has no figure for the path: for a path registered after the inventory, the `summary` of every path of the Bucket, to know whether none of its stored figures are counted; where its stored figures are not counted, one path at or under it of the kind `find` asks for, which a count may leave with no figure.

These reads read the record alone, never a listing, and a read-only server gets none of them.

## Pages

With `--all`, a command whose `--all` sends `every page, by
  cursor` calls its operation again with each `next_cursor`, until an answer has none.
`machine mounts --all` is another flag of that name: it sends the parameter `all: true` in the command's one call and asks for no other page.

## The GET form of a query of paths

Through a server, a command that asks `queryPaths` asks `queryPathsGet` instead when the query has a GET form and its request target is at most 2,000 bytes.
The request target is what the request line carries: the path, with the server's base path before `/api/v1/paths`, then `?` and the encoded query string.
The parameters are the body's members as `queryPathsGet` reads them, a list as its parameter once per element, in order.
A list parameter given once with an empty value, or written without `=`, is the empty list, and is never left out for one.
A query has no GET form when one of its lists is exactly `[""]`, which that parameter would read as the empty list. Such a query is asked with `queryPaths`, which refuses it.
Every other query has a GET form.
The answer is the same, and a cursor of either form reads the next page in both, so a command may ask its pages in both forms.
On the record itself, without an endpoint, a command asks `queryPaths`.

`du`, `ls`, `summary` and `find --group-by` ask `queryPaths`, in one of its forms, for the note of registered paths measured after the inventory in use, after their operation.

## Refresh before an inventory read

With `--refresh`, `du`, `summary` and `ls` call `refreshPath` before their
usual inventory operation. They may read `getRecord` and `getInventory` to
check that the refresh can write into a managed inventory in use and to
choose a recovery step. These reads also choose the rerun in an inventory
age note.

Send the same target as `refresh TARGET` with `require_full: true`.
Continue only when the receipt is from a live read and names the inventory
it updated. The answer must come from that inventory. Refuse any follow-up response
that reports a different inventory before printing its figures.

For an in-process Filesystem read, check the live path before calling
`refreshPath`. If it is known to be a file or an entry the walk cannot
capture as a folder, refuse before saving anything.
With `--refresh` through an endpoint, the command may first send one live
`listEntries` to refuse a non-folder before calling `refreshPath`.

If the live refresh saved a measurement for the path without updating
the inventory in use, exit 1 and print no figures. Say
“the path was measured and its measurement saved, but the inventory in use
was not updated” and give the applicable step. Offer the same read with
`--live`, or `inventory create` where a live read cannot answer. For `du` on a known file, offer `varve ls --live PARENT`.
`INCOMPLETE_COVERAGE` with `require_full` publishes nothing and keeps its
own refusal.

## Waiting

A command that [waits for a listing](waiting-for-a-listing.md) calls `getInventory` until the inventory has ended.
The commands are `refresh` of a root, `machine refresh`, `inventory create`, `inventory resume` and `inventory
  show --wait`.

## The cost of a path in a Bucket

`show` of a path in a Bucket that has an inventory in use (`inventory_id` of `getStorage`, one of the reads above)
calls `getUsage` for that path with `depth=0`, after `getPath`, for its one line `Cost:`.
With `-o json` it is not called: JSON is what `getPath` answered.

The cost read applies to any path in that Bucket.
The root and a key prefix ending in `/` both qualify.
A path that does not end in `/` names one object, and the answer gives that object's own cost ([`PathUsage`](../api/schemas/PathUsage.md)).

A refusal that [the Cost line rules](commands/show.md#the-cost-line) or [*The usage file limit sentence*](errors-inventories.md#the-usage-file-limit-sentence) give their own words leaves the line out, or prints it with those words, without a warning.
Any other failure of that one call leaves the line out,
with the warning `the cost of slug:path could
  not be read: ` and the error's sentence.
Neither changes the rest of what is shown nor the exit code.

## The tiering note of `find --group-by`

When `COST/MO` is printed, `find --group-by` calls `getUsage` once for the root of each Bucket of its groups priced from Amazon S3's table, at depth 0.
The call supplies that Bucket's note of S3 Intelligent-Tiering ([`find`](commands/find.md)).
A failure of one of these calls leaves that Bucket's note out, with a warning, and changes neither the rest of what is shown nor the exit code.

## Which flags reach the operation

A flag that is not given sends no member and no parameter, except that for a storage without an inventory in use plain `ls`, `du` and `summary` send `source: live`, but not through a read-only server ([*Choose the source*](the-inventory-first-and-live-by-name.md#choose-the-source)). Otherwise the operation's own default applies.
A repeat states nothing it was not told.
A repeat of `storage add` has no path-style conflict when neither `--s3-path-style` nor `--no-s3-path-style` was supplied.

The client leaves the operation's checks to the operation.
It sends a key, a slug, a word the operation takes as it is, and a member that does not belong to the storage's kind or protocol.
If the operation refuses the input, the client shows the refusal with exit 1.

Except when settings flags select different kinds or protocols, `storage edit` sends each flag as its `sends` says.
With settings flags that select different kinds or protocols, the CLI returns `INVALID_REQUEST` with exit 1 and sends no patch.

Exit 2 applies to [the command line's own mistakes](errors.md#command-line-mistakes).
Two rows there concern a protocol.

- `storage add` knows the kind of storage from the form of its operand alone, without the record.
  A flag whose `for` does not match that form is a command-line mistake, found before any request, with exit 2.
- For an S3 Bucket with no endpoint, the CLI checks whether `--s3-region` has the shape of an AWS region.
  In that case, a malformed `--s3-region` is a command-line mistake: `storage add` checks before any request, and `storage edit` after reading the storage.

No other command has a `for`.

## What a server can do

`getRecord` answers `server.features`, the names of what that server can do ([`Server.features`](../api/schemas/Server.md#features)).
`varve status -o
json` prints them with the rest of that answer.
The command line may read the list, with the reads above, to word a note or a next step.
It does nothing else with the list. No command is refused, left out or sent otherwise because of it.
The CLI sends what was typed. A server that cannot do it says so.
No sentence and no step of this contract depends on the list in this release.

## Operations and commands

Every operation has a command.
`getUsage`, which the browser's overview page reads, is `varve du`.
`varve version`, `completion`, `help`, `serve` and `ui` call no operation.
