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
The browser reads the list before offering live browsing, machine refresh or file patterns.

| Feature | The server | Without it, a client |
|---|---|---|
| `live.filesystem` | reads a Filesystem of its own machine as it is now: a live `listEntries`, a live `refreshPath`, the first size of a registration | reads a Filesystem from its inventory in use (`source: inventory`), and expects no first size from a registration |
| `live.s3` | reads an S3 Bucket as it is now, in the same three ways | reads an S3 Bucket from its inventory in use, and expects no first size |
| `live.gcs` | reads a GCS Bucket as it is now, in the same three ways | reads a GCS Bucket from its inventory in use, and expects no first size |
| `live.azure_blob` | reads an Azure container as it is now, in the same three ways, within what its lister reads of one (`refreshPath`, *What the lister does not read* in spec/api/refreshPath-buckets.md) | reads an Azure container from its inventory in use, and expects no first size |
| `inventory.create` | lists a whole storage itself and keeps the listing: `createInventory`, `resumeInventory`, `refreshMachine`, and `refreshPath` of a root | can import an inventory with `importInventory`. The browser hides machine refresh. A client can still request `createInventory`, `resumeInventory` or `refreshPath` of a root. |
| `query.groups` | adds up grouped totals: `group_by` of `queryPaths`, which is experimental | sends the requested grouped query. The command line shows any server refusal. |
| `file-patterns` | answers `getFilePatterns`, which is experimental: the repeating layouts of the names under one folder of a Filesystem or one path of a Bucket | does not offer file patterns |

A `live.` name ends in `filesystem` or in a Bucket's `protocol`.
This release's server always lists `query.groups`, and `live.s3`, `live.gcs`, `live.azure_blob` and `inventory.create` unless it is read-only.
It lists `live.filesystem` when it has a lister for the system's disks and is not read-only.
It lists `file-patterns` when its inventory reader supports file pattern summaries.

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
`getFilePatterns`, `listTagKeys`, `listTagValues`,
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
operation that writes, and eight that only read: five that read
outside the record, `listPublicBucketEntries`,
`getPublicBucketUsage` and `getPublicBucketLayouts`, which read a
Bucket the record does not hold, and `listMachineMounts` and
`checkMachineFilesystemMarkers`, which read the server's machine;
and three that show its machine, `listCloudAccounts` and
`getCloudAccount`, which show the AWS accounts and profiles it
reads Buckets with, and `getMachineUsage`, which shows a
machine's folders by their absolute paths. A later release that
adds an operation says which of the two it is.

**No live read.** `listEntries`, `getUsage` and
`getFilePatterns` with `source: live` answer `READ_ONLY`, with
`reason` `live_read`. With
no `source` they read the inventory in use, as they do on any
server, and refuse with `INVENTORY_REQUIRED` a storage that has
none. `features` lists no `live.` name and not
`inventory.create`, and so says what the server reads; each
storage reports its stored settings all the same, its
`live_listing` included. An S3 Bucket's
`settings.profile` is reported null, whatever the record holds.

**No object store read.** An inventory kept in an object store
(`s3://`, `gs://`, `az://`) is not read, not even its manifest:
a read of one, by `listEntries`, `getUsage`, `getFilePatterns`
or `queryPaths` or `queryPathsGet` with groups, answers `READ_ONLY`, with `reason`
`remote_inventory` and the `storage_id` and `inventory_id` of the
inventory, since each read of it can bill the account that hosts it. What the record
holds of it, `getStorage` and `getInventory` say.

**What it bounds.** A `getUsage` deeper than 3, or of the
`largest` view, which reads every folder under its path, and a
`getRecord` status view with more than 16 `tag` conditions answer
`INVALID_REQUEST` naming the parameter. It reads inventories for
at most two requests at once: usage reports, file pattern
summaries, entries, and queries of paths with groups or a summary
whose `group_figures` is not `record`. Another such request waits
at most 15 seconds for its turn, among at most 16 that wait, and
otherwise answers `UNAVAILABLE`. It looks at no folder of its
machine for an inventory: an interrupted one is not `resumable`.

**What it keeps.** It answers a read it has answered before from
the answer it kept, without reading the record or an inventory
again, until another connection commits to the record. It answers
from the record file and the inventory files it opened: replacing
them under a running server is not supported; restart it.

**Inventories are reported as they stand.** A read-only server
settles no listing: an inventory that is `pending`, `running`
or `cancelling` with no process carrying it any more is reported
so (`listInventories`, `getInventory`; *What a read settles* in
spec/api/createInventory.md) until a server that is not read-only
reads the record.

**Where it keeps its files.** A read-only server does not say
where on its machine it keeps the record: `getRecord` reports
`home_path` null, an inventory its `location` null
(`listInventories`, `getInventory`), and a storage
`inventory_use.location` null (`listStorage`, `getStorage`). It reads
no host name: `default_machine_slug` is null.

**What it still shows.** As on any server, a Filesystem reports
its absolute `settings.path` and `uri`, and a Filesystem that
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
In a folder it cannot write, it can open the record only when both
files are there already, and it refuses one without them, saying
so. A token its listener needs is not kept in the home
(spec/cli/commands/serve.md).

## Related rules

- [What the lister does not read](../refreshPath-buckets.md#what-the-lister-does-not-read)
