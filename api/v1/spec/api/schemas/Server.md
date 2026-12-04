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
The browser reads the list before offering live browsing, machine refresh or the File patterns panel.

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
This release's server always lists `live.s3`, `live.gcs`, `live.azure_blob`, `inventory.create` and `query.groups`.
It lists `live.filesystem` when it has a lister for the system's disks.
It lists `file-patterns` when its inventory reader supports file pattern summaries.

## Related rules

- [What the lister does not read](../refreshPath-buckets.md#what-the-lister-does-not-read)
