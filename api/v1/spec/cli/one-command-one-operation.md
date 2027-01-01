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
- The words ` (this machine)`, or through a server ` (the server's machine)`, beside the record's own machine; through a server, ` (this machine)` beside the machine `VARVE_MACHINE` names.
- The Filesystems under a folder that was tagged (`edit`).
- The step that would run in [a note on how to see what is in a folder](output-terminal.md#the-step-to-see-what-is-in-a-folder).
- Whether the inventory in use is newer than [one imported again](commands/inventory-import.md#the-note-on-the-listing-kept-in-use).
- The storage's current [retention policy after a waited inventory create](commands/inventory-create.md#retention-note) or refresh of a root.

## The machine a command runs on

`VARVE_MACHINE` names the machine the command runs on, by its slug or ID.
Through an endpoint, when it names another machine than the server's own (`own_machine` of `getRecord`), every command uses that machine where it would use the record's own.
The command reads `getMachine` once to know it, and `getRecord` once when the machine is recorded, and uses their answers for the rest of the command; a variable that holds the ID of the machine a `getRecord` the command already sent gave as `own_machine` is known from that answer without `getMachine`. Any other machine it names by its slug it reads each time, as it does without the variable. A failure of either fails every command that places a path, spells it by a disk of this machine, or chooses the machine that reads a Filesystem, whichever machine it is of, and nothing is sent after it: such a command never falls back to the server's machine. A command that reads a Filesystem without that choice does not read the variable: `ls --live` of the root of a Filesystem of the server's machine is listed by the server.
`machine check` and `machine refresh` with MACHINE do not read the variable.
A value that names the server's own machine changes what the command does in nothing, but it still sends those of the two reads whose answer the command does not hold yet, and a failure of either fails the command. An unset variable and any command without an endpoint send no request more; without an endpoint only `storage add` of a PATH reads the variable ([`storage add`](commands/storage-add.md#a-disk-of-another-machine)).

- A MACHINE left out names it: `machine show`, `machine edit`, `machine mounts`, `machine check` and `machine refresh` act on it, as their entries' `operation_when` say.
- A path of this computer, plain or `file://`, is on it: the command places it among its Filesystems ([*Place a local path on the machine VARVE_MACHINE names*](targets-scope.md#place-a-local-path-on-the-machine-varve_machine-names)).
- Its Filesystems are disks of this machine, which the command reads here, by the marker of each that requires one ([*Reading storage on the client or the server*](#reading-storage-on-the-client-or-the-server)).
- `machine list`, `storage show` and `status` mark it ` (this machine)`, and the server's own ` (the server's machine)`.

Only `machine edit` and `storage add` of a PATH create the machine, with `addMachine`, when the record does not have it.
No read does: `machine show`, `machine check` and `machine refresh` refuse with `MACHINE_NOT_FOUND`, `machine mounts` reports a null `machine_id`, `status` prints the machine as `MACHINE (this machine, not recorded yet)`, and a path of this computer is in no Filesystem.

Not built yet for such a machine, and refused in words that say so ([`errors`, `ON_OTHER_MACHINE`](../../cli/errors/ON_OTHER_MACHINE.yaml)): a live `ls`, `du` or `patterns` of its disk, which the server does not read and the command does not read here; `storage write-marker`; and `storage edit` that moves one of them.

## Reading storage on the client or the server

A Bucket's reader is who reads it ([`Storage.reader`](../api/schemas/Storage.md#reader)): the `client` that runs the command, or the `server`.
A Filesystem has no `reader`: the server reads the Filesystems of its own machine, and the client reads a disk of another machine, run on that machine, and sends what it read; the server never reads it ([`addStorage`](../api/addStorage.md)).
A Bucket whose `reader` is `client` is read by the client alone, with its own credentials and network, which sends what it read; the server refuses to read it.
These commands may call the operations below, in this order, in place of or beside their own operation.
The server cannot do any of these reads of a disk it does not reach.

A command is *on the machine of a disk* when the storage is a Filesystem of another machine than the record's own (`own_machine` of `getRecord`), and the folder at its `filesystem.path` on the machine where the command runs is the top of a mount, reached through no symbolic link, whose marker `.varveio-fs` names that Filesystem.
Through an endpoint, a Filesystem of the machine `VARVE_MACHINE` names must hold its marker too once it requires one (`marker_required`), which it does from the first `storage add` that wrote or found its marker ([`storage add`](commands/storage-add.md#a-disk-of-another-machine)). Only one that never had a marker is read without one: the folder at its `filesystem.path` is then the top of a mount that holds no marker ([*The machine a command runs on*](#the-machine-a-command-runs-on)).
A command that reads such a Filesystem whole, refreshes it or lists it for `machine refresh`, and finds it otherwise, refuses with `STORAGE_UNREACHABLE`, made by the command line, and the reason the server gives for a disk of its own ([`UnreachableReason`](../../openapi/components/schemas/UnreachableReason.yaml)): `not_a_mount`, `marker_missing`, `marker_mismatch` or `marker_unreadable`.
The reason is what the command found when it looked at the top once, before the read; it does not look again to explain it. The first measurement of a path registered in such a Filesystem is skipped instead.
The command reads `getStorage` and `getRecord` to know it, and reads the disk only then; it lists or reads nothing else.
With `VARVE_MACHINE` unset, `refresh` and `inventory create` through an endpoint refuse in the same way a Filesystem that requires its marker when they do not find it here ([*A disk that is not found while VARVE_MACHINE is unset*](errors-paths.md#a-disk-that-is-not-found-while-varve_machine-is-unset)): an answer from an older inventory would hide that the disk is missing.
Otherwise, on any other machine a command calls its own operation as it would for any storage, and a refusal for a disk it does not read gives the step that runs the command on the disk's machine ([`errors`, `ON_OTHER_MACHINE`](../../cli/errors/ON_OTHER_MACHINE.yaml)).
The same holds with an endpoint and without one.

A command *reads a Bucket on the client* when the Bucket's `reader` is `client` and the command reaches a server at an endpoint.
It reads `getStorage`, and for an S3 Bucket that states no profile of its own and belongs to a cloud account, `getCloudAccount` for that account's profile.
It reads the Bucket as the server would: by its settings, with the profile on the client, without credentials when the Bucket is `anonymous` or `--anonymous` is given, and with an S3 endpoint only from the Bucket's settings, never from `AWS_ENDPOINT_URL` or a profile's `endpoint_url`.
A profile the client does not have fails the read; nothing else is tried.
Without an endpoint the server is in the command's own process, and reads it there.
After a read on the client that sent credentials to an `http://` endpoint, the command prints the note it prints for a read of the server's ([`storage add`](commands/storage-add.md)).

No read falls back to another reader: a read that its reader cannot make fails.
`storage edit --reader` changes who reads a Bucket.

| Command | What it calls on the machine of a disk, or for a Bucket read on the client |
|---|---|
| `storage add` of a PATH without `--machine`, through an endpoint, for the machine `VARVE_MACHINE` names when it is not the record's own | `getMachine` to know it, and `getRecord` when the record has it. It finds the top of PATH's mount on this machine and checks it as for `--machine`, then `addMachine` when the record does not have the machine, then `addStorage` of that top. When PATH is below the top, `registerPath` of PATH and its first measurement on the client follow. These are separate requests, not one. The steps are in [`storage add`](commands/storage-add.md#a-disk-of-the-machine-varve_machine-names). |
| `machine mounts` without MACHINE or with MACHINE naming the machine `VARVE_MACHINE` names, and `machine check` and `machine refresh` without MACHINE | No operation of their own. `listStorage` when the record has the machine, and this machine's mount table for `machine mounts`; `machine refresh` lists each Filesystem of the machine on the client and [sends each listing](sending-a-listing.md). |
| `storage add --machine` for a machine that is not the record's own | `getMachine` and `getRecord` to know which it is. Before `addStorage` it checks PATH on this machine's disk, and may call `getStorage` for the ID its marker names. With `--write-marker` it writes the marker on this machine's disk after `addStorage` answers. The steps are in [`storage add`](commands/storage-add.md#a-disk-of-another-machine). |
| `refresh` of a path below the root, with live listing on, without `--inventory`, and for a disk without `--anonymous` | `beginPathRefresh`, then reads the paths of its refresh plan on the client, optionally reserves a drop-off (`reserveDropOff`) and uploads a refresh patch (`uploadDropOffFile`), then `completePathRefresh`, in place of `refreshPath`. For a Bucket path that is not registered and does not end in `/`, it reads the path with a final `/` when that is registered or its inventory is refreshable, as `refreshPath` is retried. [The read](#the-read-of-a-path-on-the-client). |
| `refresh` of the root, and `inventory create`, for a disk without `--anonymous` | Lists the storage on the client, then [sends the listing](sending-a-listing.md) (`reserveDropOff`, `uploadDropOffFile`, `commitInventory`), in place of `createInventory`. [The listing](#the-listing-of-a-storage-on-the-client). |
| `register`, and `edit` or `tag` with a value to set, when the write registered the path and its first measurement was `skipped`, without `--no-refresh`, with live listing on | After its operation, `beginPathRefresh`, a read of five seconds of the path on the client, and `completePathRefresh`. [The first measurement](#the-first-measurement-on-the-client). |
| `ls`, `du` and `patterns` with `--refresh` | The calls of `refresh` of the path, with `require_full` sent, in place of `refreshPath`, before their own operation ([*Refresh before an inventory read*](#refresh-before-an-inventory-read)). |
| `ls`, `du` and `patterns` with `--live` or `--anonymous`, for a Bucket read on the client | None: the command refuses before it reads anything (`INVALID_REQUEST`), since its live read would be the server's, with the step that adds `--refresh`, or for the root the step that runs `inventory create`. |

### The read of a path on the client

The command reads the paths of the refresh plan that `beginPathRefresh` answers in one read on the client, as a live `refreshPath` reads the storage on the server's machine ([`beginPathRefresh`](../api/beginPathRefresh.md)).
When the read has no entry or duration limit and is not `--alone`, it asks `beginPathRefresh` for `inventory_base`; for bounded reads or first measurements, it sends `include_inventory_base=false`.
When the plan returns a non-null `inventory_base`, the walk captures an inventory patch (`patch.json` and its parts) into a temporary folder.
On a disk it is one walk of the path, through the folder it checked and no other put at its path since, kept to the disk's device, following no symbolic link, writing nothing on the disk and reading no file's contents.
Of a Bucket it is one listing of the prefix and a lookup of each exact key, reading no object's contents, and it fails as the server's read fails: `STORAGE_UNREACHABLE` with its reason, or `STORAGE_NOT_LISTABLE`.
`--max-entries` and `--max-duration` limit the read on the client; `--require-full` is sent as `require_full`.
Before it completes a read of a disk, it reads the top of the disk again, and refuses to send what it read when it is no longer the same directory of the same mount and volume with the same marker, or still none (`STORAGE_UNREACHABLE`), with the sentence `LABEL cannot be reached: its disk at PATH changed while it was read`.
The reason is the one the top as found again gives (`marker_missing`, `marker_mismatch`, `marker_unreadable`); `marker_missing` too when the same top lost the marker the read found, though the Filesystem requires none; and `not_a_mount` when it is not the top of a mount, another directory, or its own marker appeared. `machine refresh` prints that sentence for the item.

When the walk produced a patch, the command reserves an `upload` drop-off with `plan_token` (`reserveDropOff`), uploads `patch.json` and each part (`uploadDropOffFile`), and passes `handle` and `patch_manifest_digest` to `completePathRefresh`.
When the walk produced no patch, the command calls `completePathRefresh` directly without reserving a drop-off.
For `completePathRefresh`, a transient `UNAVAILABLE` is retried periodically, and a lost answer, `INTERNAL`, or 408 is retried once.
`completePathRefresh` answers as `refreshPath` does, and the command prints the answer as `refresh` prints one.
When it answers `PATH_REFRESH_CONFLICT` (`path_registered`, `inventory_changed`, `plan_unknown`, `plan_used`, or `expired`), the command reads again from a new plan, at most three reads in all and while the time limit allows another, and sends `allow_new_registrations: true` with the last.
A `PATH_REFRESH_CONFLICT` it still gets is printed by its reason, with the step that runs the refresh again ([`errors`, `PATH_REFRESH_CONFLICT`](../../cli/errors/PATH_REFRESH_CONFLICT.yaml)).

### The listing of a storage on the client

The command reads `getRecord`, and refuses before it lists anything when the server is read-only (`READ_ONLY`), and then `--no-wait` (`INVALID_REQUEST`): no listing is left to the server.
It lists the storage with the Swath lister built into Varve into a temporary folder. Then it [sends the listing](sending-a-listing.md), which the server records with the `origin` `client` and tries to put in use.
A disk is listed kept to that one disk and with each entry's metadata, into a temporary folder on neither its mount nor its device; a Bucket is listed as the server's lister lists it, with the credentials a read on the client uses.
`inventory create` prints the inventory, once the server has read the listing, as it prints a listing of the server's that it waited for: [the inventory line](commands/inventory-create.md#the-inventory-line) alone, then the same notes and errors.
`refresh` of the root prints the same one line, whoever listed the storage ([*The root receipt*](commands/refresh.md#the-root-receipt)).
Both print the note that a listing was matched to its Bucket by name alone ([`storage_match`](commands/inventory-import.md#the-bucket-name-match-note)), and exit 1 when the listing was not put in use.

### The first measurement on the client

When `registerPath` or `updatePath` registered the path and skipped its first measurement, which the server does for a disk it does not read and, at an endpoint, for a Bucket read by the client, the command takes it on the client: [the read of the path](#the-read-of-a-path-on-the-client), stopped after five seconds.
A read on the client reads the path named alone, and sends each other path of the plan as `blocked`, which keeps what it has: the first measurement is published for that path alone.
The receipt, and with `-o json` the answer's `registration` and `refresh`, are those the server gives its own first measurement (*The first observation of a path being registered* in [`Storage.live_listing`](../api/schemas/Storage.md#live_listing)): `succeeded` with the source `live`, or `failed` with the refusal of the read, or `INCOMPLETE_COVERAGE` with the reason `not_reached` when the read found nothing at the path before it stopped.
The registration stands whatever the read does.

## One read after a refusal

| Refusal and condition | What the command reads and why |
|---|---|
| `storage add` receives `STORAGE_CONFLICT` on a GCS location, unless it sent `--lookup-location` | Call `getStorage` to know whether the printed step would run ([`errors`, `STORAGE_CONFLICT`](../../cli/errors/STORAGE_CONFLICT.yaml)). |
| A command receives `INVENTORY_REQUIRED` with reason `no_inventory` | Call `getStorage`, and `getRecord` for the server's own machine, to print only the steps that would run ([`errors`, `INVENTORY_REQUIRED`](../../cli/errors/INVENTORY_REQUIRED.yaml)). |
| `du` drawing its view receives `USAGE_READ_LIMIT` with reason `detail_not_stored` or `many_folders`, or `INVALID_REQUEST` on `view` | Call `getUsage` again at depth 1 with no view, to print the folders the stored totals or a read hold ([`du`](commands/du.md#two-forms)). |
| `ls --sort` `size`, `file_size` or `files` receives `SORT_READ_LIMIT` with reason `files` | Call `getUsage` at depth 1 in that order, to print the `du` step only where it answers ([`ls`](commands/ls.md#sort-a-large-bucket-level)). |
| `show` receives `PATH_NOT_REGISTERED` with non-null `details.nearest_registered_path` | Call `getPath` for that nearest registered path to print the tags the requested path inherits ([`errors`, `PATH_NOT_REGISTERED`](../../cli/errors/PATH_NOT_REGISTERED.yaml)). |
| `show` without `--include-automatic` receives `PATH_NOT_REGISTERED` for a path of a Bucket with an inventory in use | Call `getPath` again with `include_automatic`, to say that an inventory analysis registered the folder automatically ([`show`](commands/show.md)). |
| `show` of a Bucket path that ends in no `/` receives `PATH_NOT_REGISTERED` without `details.folder_path` | Call `getPath` of `PATH/`, to print the step that shows the registered folder ([`show`](commands/show.md)). |

An inventory answer of `patterns` for a Filesystem that counts no file (`subtree.file_count` 0) is followed by one `getUsage` of TARGET at depth 0, to learn whether TARGET is a folder ([`patterns`](commands/patterns-inventory.md#refuse-a-target-that-is-no-folder)).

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
| `--refresh` of `ls`, `du` and `patterns` | Before the refresh, which is then of the path the read named. |
| `untag`, and `edit` with removals alone | After the operation, where it answered a null `registration`, to name `PATH/` in the note's step when the read named it. |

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

`du`, `ls`, `patterns` and `find --group-by` ask `queryPaths`, in one of its forms, for the note of registered paths measured after the inventory in use, after their operation.

## Refresh before an inventory read

With `--refresh`, `du`, `patterns` and `ls` call `refreshPath` before their
usual inventory operation, or, for storage they read on the client, make the calls
of a read on the client ([*Reading storage on the client or the server*](#reading-storage-on-the-client-or-the-server)).
They may read `getRecord` and `getInventory` to
check that the refresh can write into the inventory in use
(`Inventory.refreshable`) and to choose a recovery step. These reads also choose the rerun in an
inventory age note.

`--refresh` excludes `--live`, `--max-duration` and `--anonymous`.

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
`--live`, or `inventory create` where a live read cannot answer. For `du` on a known file, offer `varve ls --live PARENT`, except on a disk of the machine `VARVE_MACHINE` names, which is not read live through a server: offer `inventory create` there.
`INCOMPLETE_COVERAGE` with `require_full` publishes nothing and keeps its
own refusal.

## Waiting

A command that [waits for a listing](waiting-for-a-listing.md) calls `getInventory` until the inventory has ended.
The commands are `refresh` of a root, `machine refresh`, `inventory create`, `inventory resume`, `inventory import` and `inventory
  show --wait`.
`inventory analyze` calls it until the inventory's `analysis` has ended.

## The cost of a path in a Bucket

`show` of a path in a Bucket that has an inventory in use (`inventory_id` of `getStorage`, one of the reads above)
calls `getUsage` for that path with `depth=0`, after `getPath`, for its one line `Cost:`.
With `-o json` it is not called: JSON is what `getPath` answered.

The cost read applies to any path in that Bucket.
The root and a key prefix ending in `/` both qualify.
A path that does not end in `/` names one object, and the answer gives that object's own cost ([`PathUsage`](../api/schemas/PathUsage.md)).

A refusal that [the Cost line rules](commands/show.md#the-cost-line) or [*The usage read limit sentence*](errors-inventories.md#the-usage-read-limit-sentence) give their own words leaves the line out, or prints it with those words, without a warning.
Any other failure of that one call leaves the line out,
with the warning `the cost of slug:path could
  not be read: ` and the error's sentence.
Neither changes the rest of what is shown nor the exit code.

## The tiering note of `find --group-by`

When `COST/MO` is printed, `find --group-by` calls `getUsage` once for the root of each Bucket of its groups priced from Amazon S3's table, at depth 0.
The call supplies that Bucket's note of S3 Intelligent-Tiering ([`find`](commands/find.md)).
A failure of one of these calls leaves that Bucket's note out, with a warning, and changes neither the rest of what is shown nor the exit code.

## Which flags reach the operation

A flag that is not given sends no member and no parameter, except that for a storage without an inventory in use plain `ls`, `du` and `patterns` send `source: live`, but not through a read-only server, nor for a Filesystem of another machine than the record's or a Bucket read on the client ([*Choose the source*](the-inventory-first-and-live-by-name.md#choose-the-source)). Otherwise the operation's own default applies.
A repeat states nothing it was not told.
A repeat of `storage add` has no path-style conflict when neither `--s3-path-style` nor `--no-s3-path-style` was supplied.

The client leaves the operation's checks to the operation.
It sends a key, a slug, a word the operation takes as it is, and a member that does not belong to the storage's kind or protocol.
If the operation refuses the input, the client shows the refusal with exit 1.

Except when settings flags select different kinds or protocols, `storage edit` sends each flag as its `sends` says.
With settings flags that select different kinds or protocols, the CLI returns `INVALID_REQUEST` with exit 1 and sends no patch.

Exit 2 applies to [the command line's own mistakes](errors.md#command-line-mistakes).
Two rows there concern a protocol.

- `storage add` and `storage check` know the kind of storage from the form of its operand alone, without the record.
  A flag whose `for` does not match that form is a command-line mistake, found before any request, with exit 2.
- For an S3 Bucket with no endpoint, the CLI checks whether `--s3-region` has the shape of an AWS region.
  In that case, a malformed `--s3-region` is a command-line mistake: `storage add` and `storage check` check before any request, and `storage edit` after reading the storage.

No other command has a `for`.

## What a server can do

`getRecord` answers `server.features`, the names of what that server can do ([`Server.features`](../api/schemas/Server.md#features)).
`varve status -o
json` prints them with the rest of that answer.
The command line may read the list, with the reads above, to word a note or a next step.
This is said of `features` alone: [a command that sends a listing](sending-a-listing.md) follows `server.drop_offs`.
It does nothing else with the list. No command is refused, left out or sent otherwise because of it.
The CLI sends what was typed. A server that cannot do it says so.
No sentence and no step of this contract depends on the list in this release.

## Operations and commands

Every operation has a command, with these exceptions.
The commands of [*Reading storage on the client or the server*](#reading-storage-on-the-client-or-the-server) call `beginPathRefresh` and `completePathRefresh`.
The commands that [send a listing](sending-a-listing.md) call `reserveDropOff` and `uploadDropOffFile`.
`getUsage`, which the browser's overview page reads, is `varve du`.
`varve version`, `completion`, `help`, `serve` and `ui` call no operation.
