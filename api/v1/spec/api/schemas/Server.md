# Server: rules

## features

They do not all do
the same. The order means nothing, and no name is given twice.
The list is the server's and not the record's: it is the same
on a home with no record.

A name is listed when the server has the feature at all. It
says nothing of one storage or of one request:
`Storage.live_listing`, the machine a disk is on, and every
refusal an operation states still decide those.

**The list is not closed.** Another server, and a later
release of this one, lists names that are not below; a client
ignores a name it does not know, and reads nothing into the
absence of one. A client must also work when a name below is
absent, by doing what the table says, and never by refusing
to work with the server. A server that is asked for what it
does not list refuses as it refuses anything else it does not
do: `NOT_FOUND` for a route it does not have,
`INVALID_REQUEST` for a member or a parameter it does not
take, `STORAGE_NOT_LISTABLE` for a storage it has no lister
for.

The command line sends what was typed whatever the list says and shows the server's refusal.
It may use the list only to word a note or a next step.
The browser reads the list before offering live browsing, machine refresh or path summaries.

| Feature | The server | Without it, a client |
|---|---|---|
| `live.filesystem` | reads a Filesystem of its own machine as it is now: a live `listEntries`, a live `refreshPath`, the first size of a registration | reads a Filesystem from its inventory in use (`source: inventory`), and expects no first size from a registration |
| `live.s3` | reads an S3 Bucket as it is now, in the same three ways | reads an S3 Bucket from its inventory in use, and expects no first size |
| `live.gcs` | reads a GCS Bucket as it is now, in the same three ways | reads a GCS Bucket from its inventory in use, and expects no first size |
| `live.azure_blob` | reads an Azure container as it is now, in the same three ways, within what its lister reads of one (`refreshPath`, *What the lister does not read* in spec/api/refreshPath-buckets.md) | reads an Azure container from its inventory in use, and expects no first size |
| `live.vercel_blob` | reads a Vercel Blob store as it is now, in the same three ways | reads a Vercel Blob store from its inventory in use, and expects no first size |
| `inventory.create` | lists a whole storage itself and keeps the listing: `createInventory`, `resumeInventory`, `refreshMachine`, and `refreshPath` of a root | can commit a listing with `commitInventory`: one it holds, where the server offers a drop-off (`drop_offs`), or one at a `location`. The browser hides machine refresh. A client can still request `createInventory`, `resumeInventory` or `refreshPath` of a root. |
| `query.groups` | adds up grouped totals: `group_by` of `queryPaths` | sends the requested grouped query. The command line shows any server refusal. |
| `path-patterns` | answers `getPathPatterns`: the repeating path patterns under one folder of a Filesystem or one path of a Bucket | does not offer path summaries |

A `live.` name ends in `filesystem` or in a Bucket's `protocol`.
This release's server always lists `query.groups`, and, unless it is read-only, `inventory.create` and a `live.` name for each protocol `listProtocols` answers.
It lists `live.filesystem` when it has a lister for the system's disks and is not read-only.
It lists `path-patterns` when its inventory reader supports path summaries.

## default_bucket_reader

The reader a Bucket added without one takes ([`Storage.reader`](Storage.md#reader)):
`client` or `server`. It is `server`, unless
`varve serve --default-bucket-reader client` makes it `client`, and it is
the same for every request the server answers. The server of the command
line's own process, and `varve ui`'s, always have `server`. It is always
sent, by a read-only server too. It is a property of the running server, not of the
record: a Bucket keeps the reader it was added with whatever server
later reads the record. A client of an earlier server, which does not
send it, takes `server`.

## drop_offs

The kinds of drop-off the server offers, for a client to choose from ([`reserveDropOff`](../reserveDropOff.md#the-kinds)).
Each offer has a `kind` and `max_bytes`, the most bytes all the files of one drop-off hold together.
A kind is given once, and always with its bound. [*How much a drop-off takes*](../reserveDropOff.md#how-much-a-drop-off-takes) says when the bound is held.
A client ignores a kind it does not know.

| Server | What it offers |
|---|---|
| The command line's own process, with no server, and `varve ui` | `upload`, at most 1 GiB (1,073,741,824 bytes), and `server_folder`, at most 64 GiB (68,719,476,736 bytes). |
| `varve serve` | The same two. |
| A read-only server | None: `drop_offs` is empty. |

The server cannot tell which kinds a client can reach. A client on another machine cannot use `server_folder`, although it is offered.

## Limits of drop-offs and commits

A server enforces bounded capacities, concurrency limits, and timeouts on drop-offs and commits (the local server's exact defaults are documented in `docs/internals/inventories.md`).

| Limit | Past it |
|---|---|
| Bytes in one drop-off (`max_bytes` from `Server.drop_offs`) | Status 413 for `upload`, `too_large` at commit |
| Bytes of a listing named by `location` | `too_large` |
| Open drop-offs per storage or server (listings and patches together) | `reserveDropOff` is `UNAVAILABLE` |
| Total staging bytes across drop-offs and running copies, or disk full | `uploadDropOffFile`, `commitInventory` or `completePathRefresh` is `UNAVAILABLE` |
| Files in one `upload` drop-off | `too_many_files` |
| Parts or manifest bytes in `manifest.json` or `patch.json` | `not_a_listing` or `not_a_patch` |
| Concurrent uploads, or concurrent commits and patch completions together | `uploadDropOffFile`, `commitInventory` or `completePathRefresh` is `UNAVAILABLE` |
| Time for one uploaded file to arrive (total or idle) | Status 408 |
| Time for a commit to read, copy, check, record, and activate (2 hours) | Status 408 before recording, and [`use_not_finished`](../commitInventory.md#record-it-then-put-it-in-use) after |
| Time for a patch completion before asking the record to publish (30 minutes) | Status 408 |
| Per-read key-index or decoder memory limits | `index_too_large`, `not_a_listing`, or `not_a_patch` |
| Life of a handle (24 hours for a listing; the plan's `expires_at` for a patch) | `handle_not_valid` |

A drop-off is *open* from its reservation until it is committed, completed, or expires.
The bytes of an expired drop-off or removed storage count until deleted.
The limits do not reserve disk space, and files written directly to a `server_folder` are not counted against the server's upload byte total.

## A read-only server

`read_only` is true for a server started with `--read-only`
(`varve ui`, `varve serve`). It is a property of the running
server, not of the record or of a credential, and it is always
sent: false for any other server.

A read-only server changes nothing in the record, writes nothing
of its own in the record's home (*What it still leaves in the
home*), and reads no storage and nothing of its machine for a
request. It answers from the record and the local
inventories the record already holds.

**What it answers.** These operations, and no other:
`getRecord`, `listStorage`, `getStorage`, `listPaths`,
`getPath`, `queryPaths`, `queryPathsGet`, `listEntries`, `getUsage`,
`getPathPatterns`, `listTagKeys`, `listTagValues`,
`listInventories`, `getInventory`, `listMachines` and
`getMachine`. `queryPaths` is the one `POST` among them: it
reads.

**What it refuses.** Every other operation answers `READ_ONLY`
(403), with `reason` `operation`, and does nothing. A request no operation takes, by its
path or its method, is answered as any server answers it
(`NOT_FOUND`, or 405 with `Allow`; spec/api/request-checks.md).
An operation refused whose method is not `GET` is refused once
it is routed, before its body is read; a `GET` of an operation
refused that is malformed may be refused with `INVALID_REQUEST`
first. The operations refused are every
operation that writes, and ten that only read: seven that read
outside the record, `listPublicBucketEntries`,
`getPublicBucketUsage` and `getPublicBucketPathPatterns`, which read a
Bucket the record does not hold, `checkNewStorage` and `checkStorage`,
which ask a Bucket's provider, and `listMachineMounts` and
`checkMachineFilesystemMarkers`, which read the server's machine;
and three that show its machine, `listCloudAccounts` and
`getCloudAccount`, which show the AWS accounts and profiles it
reads Buckets with, and `getMachineUsage`, which shows a
machine's folders by their absolute paths. A later release that
adds an operation says which of the two it is.

**No live read.** `listEntries`, `getUsage` and
`getPathPatterns` with `source: live` answer `READ_ONLY`, with
`reason` `live_read`. With
no `source` they read the inventory in use, as they do on any
server, and refuse with `INVENTORY_REQUIRED` a storage that has
none. `features` lists no `live.` name and not
`inventory.create`, and so says what the server reads; each
storage reports its stored settings all the same, its
`live_listing` included. A Bucket's `options` leave out each of class
`credential_ref`, such as `profile`, whatever the record holds.

**No object store read.** An inventory kept in an object store
(`s3://`, `gs://`, `az://`) is not read, not even its manifest,
since each read of it can bill the account that hosts it. A request
that would read one answers `READ_ONLY`, with `reason`
`remote_inventory` and the `storage_id` and `inventory_id` of the
inventory: `listEntries`; `getUsage` and `getPathPatterns` where the
totals and patterns an inventory analysis stored do not answer them; a
query of paths (`queryPaths`, `queryPathsGet`) whose grouped figures
read a Filesystem's inventory in use; and a read given a Bucket path
without its final slash that the inventory would decide (*A Bucket
path without its final slash* in spec/api/wire-rules.md), unless
`exact` takes it as given. What the record holds of the inventory,
`getStorage` and `getInventory` say, and what an inventory analysis
stored of it answers as on any server.

**What it bounds.** A `getUsage` deeper than 3, or of the
`largest` view, which reads every folder under its path, and a
`getRecord` status view with more than 16 `tag` conditions answer
`INVALID_REQUEST` naming the parameter. It reads inventories for
at most two requests at once: usage reports, path summaries
from when they first read the listing of an inventory, its
key index included (a stored answer, or a refusal of a Bucket path by
the record's own count, reads none and waits for no turn: `getPathPatterns`,
*A large path*; a Filesystem path the record counts too many files
under is refused once it has its turn, before its listing is opened),
entries,
the lookups that decide a Bucket path given without its final slash
(`getPath`, `getPathPatterns`), and queries of paths whose grouped figures
read a Filesystem's inventory in use. Another such request waits
at most 15 seconds for its turn, among at most 16 that wait, and
otherwise answers `UNAVAILABLE`. Once it has its turn, a request
reads for at most 2 minutes, whatever its `max_duration_seconds`,
and then answers `UNAVAILABLE`. Turns go to requests in the order
they asked. A request whose client has gone is not given a turn.
Identical requests asked at once wait for one read, which ends once
the clients of all of them have gone. Each is given the answer when
it is a success or a refusal that depends only on the request and
the record (any 4xx but 408, 409, 429 and 499), and otherwise reads
anew, once. One request reads at most about a million objects of a
Bucket's inventory for a path summary, but one with `read_large`, which reads
the path whole within the time a path summary has (`getPathPatterns`, *A
large path*), and entries in name order read their
page. A level sorted otherwise and a usage report the stored totals
cannot answer read at most 5,000,000 files under their path, not the
100,000,000 of a server that is not read-only, and are refused where
they would read more, counted before they read; one whose count
neither the record nor the inventory's key index gives is read whole.
A usage report holds the figures of at most 40,000 folders at once,
not 300,000 (`getUsage`, *Stored totals*), and a level sorted
otherwise, each of whose entries is held and sized as such a folder
is, has at most 40,000 entries, not 1,000,000 (`listEntries`). An answer its client has not
taken is given up 5 minutes after the request was read by
`varve serve --read-only`, and 3 minutes after by
`varve ui --read-only`. It looks at no
folder of its machine for an inventory: an interrupted one is not
`resumable`.

**What it keeps.** It may answer a read it has answered before from
the answer it kept, without reading an inventory again, until
another connection commits to the record. It keeps a complete
success of at most 8 MiB, within 64 MiB for all its answers, the
least recently used given up first, and none for a request with
`max_duration_seconds` or `anonymous` or whose answer depends on
the time it is asked or on how fast it read: a path summary that
stopped early (`PathPatterns.read_stopped`), and a page of entries
whose time to sum its key prefixes ended, are not kept. It answers
from the record file and the inventory files it opened: replacing
them under a running server is not supported; restart it.

**Inventories are reported as they stand.** A read-only server
settles no listing: an inventory that is `pending`, `running`
or `canceling` with no process carrying it any more is reported
so (`listInventories`, `getInventory`; *What a read settles* in
spec/api/createInventory.md) until a server that is not read-only
reads the record.

**Where it keeps its files.** A read-only server does not say
where on its machine it keeps the record: `getRecord` reports
`home_path` null, an inventory its `location` and
`imported_from` null (`listInventories`, `getInventory`), and a storage
`inventory_use.location` null (`listStorage`, `getStorage`). It reads
no host name: `default_machine_slug` is null.

**What it still shows.** As on any server, a Filesystem reports
its absolute `filesystem.path` and `uri`, and a Filesystem that
holds the home shows it among its folders, with
[Varve's own paths](../wire-rules.md#varves-own-paths) in it. The
record's own machine reports its `slug`, which is the host's
name unless another was given. A Bucket reports the ID of the
cloud account it belongs to, `cloud_account_id`, though not the
account.

**What it still leaves in the home.** Reading a record, SQLite can
leave an empty write-ahead log and its index beside it
(`varve.db-wal`, `varve.db-shm`), as any read of the record can;
the record is unchanged. It writes nothing else there: it takes no
lock, repairs no file mode, and refuses, unchanged, a record at any
schema version but the one its release writes, an empty one that
no open has finished included, rather than finish or change it.
It refuses a home that holds no record, and creates nothing there.
In a folder it cannot write, it can open the record only when both
files are there already, and it refuses one without them, saying
so. A token its listener needs is not kept in the home
(spec/cli/commands/serve.md).

## Related rules

- [`reserveDropOff`](../reserveDropOff.md)
- [What the lister does not read](../refreshPath-buckets.md#what-the-lister-does-not-read)
