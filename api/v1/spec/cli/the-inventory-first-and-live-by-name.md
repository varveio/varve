# The inventory first, and live by name

The CLI chooses a source for `ls`, `du` and `patterns` after resolving TARGET. Neither a failed inventory read nor a failed live read triggers a retry from the other source.

## Choose the source

| Storage, selection and command | What the CLI requests |
|---|---|
| Any storage with an inventory in use, without `--live` | Omit `source` to read the inventory in use. |
| Storage without an inventory in use, without `--live`, through a read-only server, or a Bucket read on the client | Omit `source`: the server answers `INVENTORY_REQUIRED`. |
| A Filesystem of another machine than the record's without an inventory in use, without `--live` | Omit `source`: the server answers `INVENTORY_REQUIRED`, with the step that lists the disk on its machine. |
| A Bucket read by the client, read on the client ([*Reading storage on the client or the server*](one-command-one-operation.md#reading-storage-on-the-client-or-the-server)), with `--live` | Nothing: the command refuses, since the server, which would make the read, does not read the Bucket. `--refresh` reads it on the client. |
| Storage without an inventory in use on any other server, or with `--live` | Send `source: live`. |

No server reads a disk of another machine live, and these commands read none on the client either: they read the listing in use, which `inventory create` makes on the disk's machine ([*Reading storage on the client or the server*](one-command-one-operation.md#reading-storage-on-the-client-or-the-server)).

Only a server at an endpoint can be read-only. To tell, the CLI reads the record (`getRecord`, `Server.read_only`) before it reads a storage with no inventory in use through one, and only then. A server that does not answer that read is taken not to be read-only.

A live Filesystem read requires a reachable disk on the server's own machine with live listing enabled.
Live Bucket listings require live listing enabled and follow the [provider rules](../api/listEntries.md).
None of these commands takes `--source`.

## What a live read keeps

A live `ls` lists one level for this answer and records nothing.
A live `du` walks the folder once and totals the entries as they arrive.
A live `patterns` reads a temporary inventory and removes it before answering, on every exit.
None of these live reads writes an observation or changes the inventory in use.

`--live` never means refresh. For a registered path below the root, `varve refresh TARGET` measures the path under the [refresh source](../api/refreshPath-source.md) and [publication rules](../api/refreshPath-publication.md).
