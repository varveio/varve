# varve status: rules

- When the examples were asked for and could not be read, the answer has `status.conventions_error` and no `conventions` (`RecordStatus`): the command prints every other line as it does without the examples, and on standard error, where the examples would end, the warning `the examples could not be read: ` and the error's `message`. The exit code stays 0, since the status was answered, and `-o json` prints the answer, which holds the error. An answer without the examples and without that error has none to show, and prints no warning

- On a record that has no machine yet (`own_machine` is null), and through a
  server with `VARVE_MACHINE` naming no machine, or one the record does not
  have yet, `table` ends with
  one line more on standard output, after `Here:`, which is what to run first:
  `To see this machine's disks, run varve machine mounts.`, exactly, with its
  full stop, but that the command has the connection flags typed to `status` as
  a step has them ([*Errors*](../errors.md)), with no token value:
  `To see this machine's disks, run varve --endpoint URL machine mounts.`. A
  connection that no command can carry has no such line, nor has one to a
  read-only server, which refuses `machine mounts` ([`Server`](../../api/schemas/Server.md#a-read-only-server)).
  A record that has a machine does not print it.

- `-o json` prints the `Record` whole, and so the `features` of the server asked
  ([`Server.features`](../../api/schemas/Server.md#features)). Its `lines` in the [command entry](../../../cli/commands/status.yaml) print none
  of them.

- Human and JSON output present the same requested sections. Even without flags,
  `status` requests `view=status` in a single `getRecord` read. Through a server
  with `VARVE_MACHINE` set, the command reads the machine and the record once
  before, to learn which machine it runs on
  ([*The machine a command runs on*](../one-command-one-operation.md#the-machine-a-command-runs-on)). Its JSON includes
  the `status` member alongside the other top-level members of `Record`.
  `location` is the working directory as
  this client placed it, a storage ID and a path (`RecordLocation`), and every
  place in the answer keeps its storage ID and path. Optional display data in
  `status.here` supplies the address for the location and nearest registration.
  A client that reads the record's own home and placed the working directory in
  no storage itself sends the folder of the record's own machine,
  `{"id": "-", "path": "/work/runs"}`, which the server places in that same read
  (`RecordLocation`). Through a server with `VARVE_MACHINE` naming a machine the
  record has, the client sends the folder on that machine, by its ID, when no
  Filesystem of it holds the working directory
  ([*Place a local path on the machine VARVE_MACHINE names*](../targets-scope.md#place-a-local-path-on-the-machine-varve_machine-names)). The server is sent no TARGET: `--under` is resolved by
  this client before the read, as `find --in` resolves one
  ([machine scope](../targets-scope.md#search-under-a-machine-path)), and a TARGET that does not resolve is that
  failure, exit 1, with no read sent. Display the sanitized endpoint in human
  output.

- Exit 0 for an answered read, including empty, unplaced, interrupted inventory or no examples. Reading a missing home leaves the home and database absent. Exit 1 for a failed read or unresolved explicit target, 2 for invalid syntax before sending, and 130 on interruption. An unavailable selected server gives UNAVAILABLE on stderr (standard error envelope for JSON), empty stdout and exit 1.

## Placement examples

When the caller requests examples, use the sample returned by [RecordStatus.conventions](../../../openapi/components/schemas/RecordStatus.yaml).

| Returned sample | Last line |
|---|---|
| `items` is empty | Print `no suitable example shown` for this sample only. |
| The sample has examples and `more` is true | Append `more suitable examples not shown` after its last example. |
| The sample has examples and `more` is false | End at its last example. |

For six described registrations under `work:`, print five examples followed by the omission message.

## The include flag

Send view=status and include=conventions.

## The under flag

Request view=status and include conventions. Send the exact identity in under (`RecordScope`) as resolved by the client, as `find --in` reads TARGET.

| Resolved target | Identity |
|---|---|
| Path on a storage | Storage ID and path within that storage |
| Machine path | Machine ID and absolute path |

## The tag flag

Request view=status and include conventions. Send tag for each supplied tag.

## The Record line

Print `home_path`, and through a server ` at ` and the endpoint, as in `Record:  /home/ana/.varveio at http://127.0.0.1:7410`.
A read-only server sends `home_path` null ([`Server`](../../api/schemas/Server.md#a-read-only-server)): print the endpoint alone, as in `Record:  http://127.0.0.1:7410`.

## The Machine line

Print the machine slug, and through a server ` (the server's machine)` after it. If `own_machine` is null, print `none yet`.
Through a server with `VARVE_MACHINE` naming another machine than the server's own, print that machine's slug and ` (this machine)` after it, or the name the variable gives and ` (this machine, not recorded yet)` when the record does not have it.

## The Here line

When placed, show the working directory by address, for example `work:atlas/runs`. If display data is missing or has no typable address, use `ID:path`.
Print `not in a recorded Filesystem` when no Filesystem holds the working directory.
Use the same message [through a server](../targets-scope.md#place-an-unmapped-local-path-through-a-server) when neither the path map nor a marker places it, and when no Filesystem of the machine `VARVE_MACHINE` names holds it.

## The record counts

Print Record contains N Filesystems, N Buckets, N registered paths. Pluralize each count.
Use `status.counts.filesystem_count`, `status.counts.bucket_count` and `status.counts.registered_path_count` in that order.

## The inventory activity counts

Use `status.activity` for the counts. Show In progress when inventories are running.
Needs attention counts interrupted inventories only. Its `interrupted_inventory_count` excludes superseded inventories.

## The nearest registration line

When the working directory is at or below a registration, print its address. Use the same fallback as [`Here:`](#the-here-line).

## Effective tags

Show this line when the nearest registration has any effective tags.

## Measurements

Use `status.measurements` for never-refreshed registrations and storages with observations newer than the inventory in use. Omit empty sections.
