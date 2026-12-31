# Sending a listing to the server

Four commands take a listing the client holds to the server:

- `inventory create` and `refresh` of a root, for [storage the client reads](one-command-one-operation.md#reading-storage-on-the-client-or-the-server);
- `machine refresh`, for [the machine `VARVE_MACHINE` names](commands/machine-refresh.md#the-machine-varve_machine-names);
- `inventory import` of a folder.

`inventory import` of an address in an object store sends nothing: [the server reads it there](commands/inventory-import.md#the-listing-location).
Each makes the same calls. `machine refresh` makes them for one disk after another. The user types one command, and nothing it prints names these steps.

## The calls, in order

1. `getRecord`, for what the server offers. A read-only server is refused (`READ_ONLY`), and so is a [choice the server does not offer](#choose-how-the-files-travel).
2. The listing. `inventory create`, `refresh` and `machine refresh` list the storage into a temporary folder. `inventory import` finds the listing at its LOCATION.
3. [`reserveDropOff`](../api/reserveDropOff.md), with the kind chosen below. `inventory create`, `refresh` and `machine refresh` send `origin: client`, and `inventory import` sends `origin: imported`.
4. The files: the manifest, and the parts it names. For `upload`, one [`uploadDropOffFile`](../api/uploadDropOffFile.md) for each. For `server_folder`, the command writes them at the drop-off's `put_at`. It creates each file once and overwrites none.
5. [`commitInventory`](../api/commitInventory.md), with the handle and the digest the command took of its own copy of the manifest.

The server answers the commit at once and then reads the listing. The command [waits until it has](waiting-for-a-listing.md), and prints the inventory as it ended.
It removes its temporary folder whatever happens. It deletes nothing at the drop-off.

## Choose how the files travel

The server says which [kinds of drop-off](../api/reserveDropOff.md#the-kinds) it offers. The command takes the first row that applies.

| When | Kind |
|---|---|
| `VARVE_DROP_OFF_KIND` names a kind | That kind, and no other. |
| The command has no endpoint | `server_folder` |
| `upload` is offered, and the listing's files together are within its `max_bytes` | `upload` |
| `server_folder` is offered, the files are within its `max_bytes`, the endpoint is a local socket or named pipe, and `VARVE_MACHINE` names no other machine than the server's own | `server_folder` |

So nothing has to be set up on one machine.
A command that is its own server uses a folder in the record's home. So does one that reaches `varve serve` at its socket, for a listing over 1 GiB.
With `VARVE_MACHINE` naming [another machine than the server's own](one-command-one-operation.md#the-machine-a-command-runs-on), recorded or not, the command is not on the server's machine, even at a socket. It then uses `server_folder` only when `VARVE_DROP_OFF_KIND` names it.
The size is known only once the listing is made.
Whatever the kind, the server copies the listing into its record.
A kind that fails is not replaced by another.

`VARVE_DROP_OFF_KIND` is `upload` or `server_folder`. Any other value is a [mistake of the command line](errors.md#command-line-mistakes), exit 2.
A command that sends no listing does not read it.

## Send again after a passing failure

- A file or a commit answered `UNAVAILABLE` by the server is sent again, once a second for at most a minute.
- A commit answered `INTERNAL` by the server is sent again in the same way, within the same minute. A file is not.
- A commit whose inventory failed with `UNAVAILABLE` is sent again within the same minute. That makes a new inventory.
- When the connection ends before the answer to a file or a commit, the command sends that request once more.

A commit sent again has the same handle.
A failure that remains is the command's error.

A file the command writes itself, at a `server_folder`, is never written over.
When its writing fails, the command reserves another drop-off, once, and writes every file there.

### When the listing may have been recorded

The server can still answer the commit itself `UNAVAILABLE` or `INTERNAL` when the minute ends. It may have begun to record the listing all the same, and the command run again could record it twice.

1. The sentence is the server's message, followed by `; the listing may have been recorded, so look before you send it again`. The line of a disk of `machine refresh` has the same sentence.
2. Print the step `to see what is recorded: varve inventory list SLUG`.
3. For `INTERNAL`, print the steps that [its entry](../../cli/errors/INTERNAL.yaml) gives after that one.

## Refusals

Each of these gives exit 1, and leaves no inventory of the listing, but for the last two rows.

| Refusal | Code and reason | Sentence |
|---|---|---|
| The server is read-only | `READ_ONLY`, `operation` | `the server is read-only, so SLUG is not listed`; for `machine refresh`, `the server is read-only, so the disks of MACHINE are not listed`; for `inventory import`, `the server is read-only, so it takes no listing` |
| The server offers no drop-off, and is not read-only | `NOT_IMPLEMENTED` | `this server takes no listing from a client` |
| `VARVE_DROP_OFF_KIND` names a kind the server does not offer | `INVALID_REQUEST`, `kind_not_offered` | `this server does not offer the drop-off KIND, which VARVE_DROP_OFF_KIND names` |
| No kind of the table takes a listing of this size, or the one `VARVE_DROP_OFF_KIND` names does not | `INVALID_REQUEST`, `limit_bytes` in the details | `the listing is SIZE, and this server takes at most LIMIT from this client` |
| The storage takes no listing of this origin | The refusal of [`reserveDropOff`](../api/reserveDropOff.md#who-may-send-a-listing) | the server's message |
| The command cannot write at the drop-off's `put_at` | `UNAVAILABLE` | `the listing cannot be written to PUT_AT: ` and the reason |
| The handle is no longer valid | `INVALID_REQUEST`, `handle_not_valid` | the server's message |
| The server refuses the listing | `INVALID_INVENTORY`, with [its reason](../api/commitInventory.md#check-the-listing) | the server's message. A `failed` inventory with the same error stays in `varve inventory list`. |
| The inventory was deleted before the command saw how it ended | `INVENTORY_NOT_FOUND` | the server's message |

An inventory that was `canceled` or `interrupted` while the command waited is printed as a listing that ended so is, with exit 1.

The command makes these itself, but for the ones that show the server's message. It makes the first three before it lists anything.
For `machine refresh`, those three refuse the command. Any later one is [the error of that disk's item](commands/machine-refresh.md#the-machine-varve_machine-names), and the command goes on to the next disk.
It reserves the drop-off once the listing is made, so nothing is transferred for a storage that takes no such listing.
For a listing that is too large, with an `http://` endpoint at a loopback address, print the step `to send it on the server's machine: use the server's socket as the endpoint`. Leave the step out when `VARVE_MACHINE` names another machine than the server's own.
For `handle_not_valid`, print the step `to send the listing again: run the command again`.
For `INVENTORY_NOT_FOUND`, print the step `to see what is recorded: varve inventory list SLUG`.
An interrupted command exits 130. The listing it was making or sending is not recorded, unless the commit was sent: [the server then goes on](waiting-for-a-listing.md#interrupt-a-wait).
