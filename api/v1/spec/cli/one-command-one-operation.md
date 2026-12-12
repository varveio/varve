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
| `show` receives `PATH_NOT_REGISTERED` with non-null `details.nearest_registered_path` | Call `getPath` for that nearest registered path to print the tags the requested path inherits ([`errors`, `PATH_NOT_REGISTERED`](../../cli/errors/PATH_NOT_REGISTERED.yaml)). |

For a TARGET typed as a bare word shaped like a slug or ID that names no entry in the working directory, either refusal below triggers a read.

- The command receives `STORAGE_NOT_FOUND`.
- The word was placed in a Filesystem of the record and the command prints any other failure as text.

On either refusal, call `getStorage` for the word to learn whether a storage has it as its slug or ID.
See [the other spelling](targets-forms.md#suggest-the-other-spelling-after-a-refusal) and [`errors`, `STORAGE_NOT_FOUND`](../../cli/errors/STORAGE_NOT_FOUND.yaml).

## Reads that learn which path was meant

For a TARGET of a recorded Bucket whose path does not end in `/` ([*A Bucket path without its final slash*](targets-forms.md#a-bucket-path-without-its-final-slash)), a command may make these calls.
Each `listEntries` here asks for one entry (`limit: 1`). It reads the source the command's own read would choose, and live for at most five seconds.

| Command and condition | What the command reads, then calls |
|---|---|
| `register`, or `edit` or `tag` with a value to set, without `--exact` | Before its operation: `listEntries` of `PATH`; when refused as absent, `listEntries` of `PATH/`; when that has an entry, `getPath` of `PATH`. Then its operation, for `PATH/` when `getPath` refused `PATH` with `PATH_NOT_REGISTERED`. |
| `ls` refused for `PATH` with `INVALID_PATH` and any reason but `not_a_folder` | `listEntries` of `PATH/`; when that has an entry, `ls` of `PATH/` again. |
| `du` answered for `PATH` with a null `kind` and a `full` coverage | The same. |
| `summary` refused for `PATH` with `INVALID_PATH` | `listEntries` of `PATH`; when refused as absent, the same. |
| `--refresh` of `ls`, `du` or `summary`, refused with `PATH_NOT_REGISTERED` for `PATH` | As `summary`, from the inventory in use; when `PATH/` has an entry, its refresh and read for `PATH/`. |
| `show`, `unregister` or `untag`, or `edit` with removals alone, refused with `PATH_NOT_REGISTERED` or answered with a null `registration` for `PATH` | Its operation again for `PATH/`. When that is refused or null too, the command reports the first answer. |
| `refresh` refused with `PATH_NOT_REGISTERED` for `PATH` | `getPath` of `PATH/`; when it answers, `refreshPath` of `PATH/`. |

`listEntries` refuses `PATH` as absent with `INVALID_PATH` and no `reason` or the `reason` `not_in_inventory` ([`listEntries`](../api/listEntries.md#a-path-the-inventory-does-not-have)).
A failure of any of these reads leaves the TARGET as typed and changes nothing else.
A live read among them prints the note of a Bucket's credentials sent over `http`, as the command's own live read does.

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

A failure of that one call leaves the line out,
with the warning `the cost of slug:path could
  not be read: ` and the error's sentence,
and changes neither the rest of what is shown nor the exit code.

## The tiering note of `find --group-by`

When `COST/MO` is printed, `find --group-by` calls `getUsage` once for the root of each Bucket of its groups priced from Amazon S3's table, at depth 0.
The call supplies that Bucket's note of S3 Intelligent-Tiering ([`find`](commands/find.md)).
A failure of one of these calls leaves that Bucket's note out, with a warning, and changes neither the rest of what is shown nor the exit code.

## Which flags reach the operation

A flag that is not given sends no member and no parameter, except that for a Filesystem without an inventory in use plain `ls`, `du` and `summary` send `source: live`. Otherwise the operation's own default applies.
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
