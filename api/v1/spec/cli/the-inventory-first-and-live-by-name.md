# The inventory first, and live by name

The CLI chooses a source for `ls`, `du` and `summary` after resolving TARGET. Neither a failed inventory read nor a failed live read triggers a retry from the other source.

## Choose the source

| Storage, selection and command | What the CLI requests |
|---|---|
| Any storage with an inventory in use, without `--live` | Omit `source` to read the inventory in use. |
| Storage without an inventory in use, or with `--live` | Send `source: live`. |

A live Filesystem read requires a reachable disk on the server's own machine with live listing enabled.
Live Bucket listings require live listing enabled and follow the [provider rules](../api/listEntries.md).
None of these commands takes `--source`.

## What a live read keeps

A live `ls` lists one level for this answer and records nothing.
A live `du` walks the folder once and totals the entries as they arrive.
A live `summary` reads a temporary inventory and removes it before answering, on every exit.
None of these live reads writes an observation or changes the inventory in use.

`--live` never means refresh. For a registered path below the root, `varve refresh TARGET` measures the path under the [refresh source](../api/refreshPath-source.md) and [publication rules](../api/refreshPath-publication.md).
