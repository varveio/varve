# varve inventory cancel: rules

The receipt reports the stop request and the inventory's state.

## The TSV row

Use the [single TSV row](../output-columns.md#one-item-in-tsv) of `inventory list` for the inventory the operation returned.
The row does not distinguish a new stop request from one already made.
The first receipt line reports that distinction. With `-o json`, read `changed`.

## The stop receipt

| Returned state | First line |
|---|---|
| `changed` is true | `Requested stop of ID` |
| Unchanged and `cancelling` | `ID is stopping already; nothing changed` |
| Unchanged and ended | `ID is not active; nothing changed` |

The exit code is 0 in each case.
