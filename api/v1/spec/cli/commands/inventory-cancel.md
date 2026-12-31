# varve inventory cancel: rules

The receipt reports the stop request and the inventory's state.

## The TSV row

Use the [single TSV row](../output-columns.md#one-item-in-tsv) of `inventory list` for the inventory the operation returned.
The row does not distinguish a new stop request from one already made.
The first receipt line reports that distinction. With `-o json`, read `changed`.

## The stop receipt

| Returned state | First line |
|---|---|
| `changed` is true, and the inventory is `completed` | `Requested stop of the analysis of ID` |
| `changed` is true otherwise | `Requested stop of ID` |
| Unchanged and `canceling` | `ID is stopping already; nothing changed` |
| Unchanged, and its `analysis` is `canceling` | `the analysis of ID is stopping already; nothing changed` |
| Unchanged and ended | `ID is not active; nothing changed` |

The exit code is 0 in each case.

A command without an endpoint is a process of its own, and does not see an analysis that a running server of the same record makes.
So when it changed nothing, and the inventory is the one in use of a Bucket and has no `analysis`, it prints `note: this command cannot see an analysis that a running server makes` on standard error, with the step `to stop one: varve inventory cancel ID --endpoint URL`.
