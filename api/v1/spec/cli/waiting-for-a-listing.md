# Waiting for a listing

A refresh of a root, `machine refresh`, `inventory create` and `inventory
resume` start or join a listing of the whole storage.
The operation answers at once (202, 201 or 200) and the server carries on.
The command waits for the listing by default, with a server and without one.

A command that [sends or imports a listing](sending-a-listing.md) waits in the same way for the server to read it, and `inventory analyze` for its analysis ([below](#wait-for-an-analysis)). Neither takes `--no-wait`, except `inventory import --format` when the server converts the report.

## When to stop polling

The command asks `getInventory` again until the answer's `status` is one of the four that end a listing (`completed`, `failed`, `canceled`, `interrupted`).
It stops at that answer and prints the inventory as the answer gave it.
It waits for nothing after that answer.

### When the server does not answer

A request that gets no answer, or 502, 503 or 504, does not end the wait: the work goes on at the server.
No answer is a connection that fails, and also one that stays open with no whole answer 30 seconds after the request.
The command asks again, after half a second at first and then twice as long each time, up to 5 seconds.
Its progress line stays as it was.
A minute after it sent the first request without an answer it gives up, exit 1. This holds for every wait on this page, with an endpoint or without one.
Any other failure ends the wait at once.

With an endpoint, the error is the failure of the last request followed by `; what the command waited for goes on there`.
For a server that says nothing, that failure is `UNAVAILABLE`: `the server gives no answer`.
Its step is `to see how it ends: varve inventory show ID --wait`, or for an analysis `to see its analysis: varve inventory show ID -o json`.

The operation [settles a listing in one transaction](../api/createInventory.md#one-transaction-settles-it).
For a `completed` listing, that transaction also puts it in use or records in `use_error` why it was not (`createInventory`).
No answer shows an inventory `completed` whose use is undecided.

## Exit status after waiting

An inventory that lists a whole storage *was put in use* when it is `completed` and its `use_error` is null.
Its `in_use` can be false by then only because another inventory has been put in use since.

The four commands that start or join the listing promise a listing in use.
They exit 0 only when every inventory they waited for was put in use, and 1 for any other end.
A script that waits and then reads what the storage has would otherwise go on with the inventory that was in use before.

`varve inventory show INVENTORY --wait` waits in the same way and promises the same.

| End of the inventory shown with the wait flag | Result |
|---|---|
| The inventory ended `completed` and its `use_error` is null | The command exits 0. |
| The inventory reached one of the three other ends | The exit code is 1. |
| The inventory ended `completed` and its `use_error` is not null | The exit code is 1. The command shows its line `Not in use because:`. |

An inventory that nobody asked to put in use has no `use_error`.
This covers one imported with `--no-use`, or one that left the listing in use as it was ([*Its use*](../api/commitInventory.md#its-use)).
The value is null then, and the command exits 0 for such an inventory.

Without `--wait`, `varve inventory show INVENTORY` shows the inventory as it is and exits 0.

## Wait for an analysis

`inventory analyze` asks `getInventory` for the inventory that `analyzeInventory` answered, with the `id` of its `analysis`, until that analysis has ended.
It never prints the result of another ([*How long it is kept*](../api/analyzeInventory.md#how-long-it-is-kept)).

| `analysis` at the last answer | Result |
|---|---|
| `completed` | The command prints its `result`, and exits 0. |
| `failed` | Its `error` is the command's error, exit 1. |
| `canceled` | `CANCELED`: `the analysis of SLUG was canceled, and nothing was stored`, exit 1. |
| `interrupted` | `UNAVAILABLE`: `the server stopped before the analysis of SLUG ended, and nothing was stored`, exit 1. |
| Null: the server restarted, or another inventory was analyzed since | `UNAVAILABLE`: `the server no longer knows how the analysis of SLUG ended, as after a restart`, exit 1. |
| Another `id` | `UNAVAILABLE`: `another analysis of SLUG has started since, and the server no longer knows how this one ended`, exit 1. |

The last four have the step `to analyze it again: varve inventory analyze SLUG`.

Run again with the same options while the analysis goes on, the command waits for that one.

## Return before the listing ends

`--no-wait` prints the operation's answer at once and waits for nothing.
The part of the entry's [`exit_1_when`](../../cli/commands/) that is about waiting then does not apply.

The flag needs a server to carry the listing.
Without an endpoint the listing lives only as long as the command (`createInventory`, [Who carries the listing](../api/createInventory.md#who-carries-the-listing)).
There, `--no-wait` is a [command-line mistake](errors.md#command-line-mistakes).
`varve inventory show INVENTORY --wait` waits for a listing started with the no-wait flag.

## Progress while waiting

While it waits, the command shows progress under the [terminal output rules](output-terminal.md#progress), as `swath
list` shows its own.
It shows nothing for the first second, so a listing that ends sooner shows none.
Then it writes a line every second over the last, showing how far the listing had got at the last answer.

The line shows the phase with the storage.

| Inventory status at the last answer | Phase on the progress line |
|---|---|
| `pending` | `starting` |
| `running` | `listing`, `reading` when the server reads a listing that was sent or imported, `analyzing` for an analysis |
| `canceling` | `canceling` |

The line shows the entries listed, or read.
For a Bucket, show their size, leaving it out while it is zero.
For a Filesystem, show their space on disk with `on disk` after it.
Show `0 B on disk` when it is nothing and `— on disk` while it is unknown, including before the first progress.

The line shows the time the command has waited and the entries a second between the listing's last two progress reports, by the reports' own times.
A line drawn before the next report repeats that rate.
It also shows the listing's average, its entries over the time it had run at its last progress.
The line shows the average for both until the attempt has two reports, when the last report's time does not follow the one before, and when the listing has no progress to show.

A line leaves out whole parts at its end rather than pass the width of the terminal.
`NO_COLOR`, `--no-color` and `TERM=dumb` stop its color.
The command removes the line when the wait ends, however it ends.
Standard output is the same with it and without it.

## Interrupt a wait

Interrupting a command that waits (Ctrl-C) ends the command with exit 130.
Without a server that ends the listing, which is then `interrupted` and can be resumed.
With a server the listing goes on.
The server's read of a listing that was sent or imported, and an analysis, end and go on in the same way, but neither can be resumed: run the command again.
`varve inventory cancel ID` stops one that goes on.
