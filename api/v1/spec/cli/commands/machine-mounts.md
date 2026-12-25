# varve machine mounts: rules

- Without MACHINE the command sends `-` in the machine's place, which on this one route names the record's own machine whether or not the record has one yet (`listMachineMounts`), and makes no read before it but those of the machine `VARVE_MACHINE` names, through an endpoint ([*The machine a command runs on*](../one-command-one-operation.md#the-machine-a-command-runs-on)). So on a record that has no machine it exits 0, prints the mounts and creates no machine: in JSON `machine_id` is null and every mount's `storage_id` is null, in a table the STORAGE column is empty, and afterwards `varve machine list -o json` still has `total` 0 and no item.

- When a mount listed has `add` and no Filesystem recorded there, `table` and
  `wide` end with a note on standard error, after the table, counting those
  mounts and naming the next step for the first of them:
  `to add a disk: varve storage add PATH --mount-only`, PATH quoted as a command step quotes
  it ([*Errors*](../errors.md)), except that outside Windows a PATH that holds a
  control character ([*Hostile names*](../output-names.md#hostile-names)) is one `$'…'` word as
  [*The form to type*](../output-names.md#the-form-to-type) writes it, so that a POSIX shell reads the
  path itself and not its escaped text. `tsv` and `json` print no note.
  `--mount-only` adds the disk by the top of its mount alone: once the disk is
  unplugged, `storage add` of the folder it left would add the disk that holds
  that folder.
  A mount whose path this machine does not read as absolute, such as a POSIX
  path of the server's machine on Windows, is not named.
  Through an endpoint, when `VARVE_MACHINE` names another machine than the
  server's own, `storage add` of a PATH is about that machine, and the step is
  the same for a disk of it. There is no note where `storage add` cannot add a disk of
  that machine: one named by an ID the record does not have or by a slug no
  machine can take. When MACHINE names another machine, the
  step is `varve storage add PATH --machine MACHINE --mount-only`: without
  `--machine`, `storage add` would add a disk of the machine the variable
  names.

## The machine VARVE_MACHINE names

Without MACHINE, or with MACHINE naming it, through an endpoint, when `VARVE_MACHINE` names another machine than the server's own, the command calls no `listMachineMounts`.
It reads this machine's mount table and, when the record has the machine, its Filesystems from `listStorage`, and reports by the rules of `listMachineMounts`: the same mounts listed, described the same way, with `storage_id` the Filesystem of that machine recorded at each.
When the record does not have the machine, `machine_id` is null and every `storage_id` is null; the command creates no machine.

## The SIZE column

When `space` is null use [the unknown figure `—`](../output-human.md#lower-bounds).

## The STORAGE column

In a table, use the Filesystem's slug. Leave the cell empty when no Filesystem is recorded there.

## The NOTES column

Compose the mount details and exclusions from `label`, `docker_volume`, `omitted_reason`, `container_root`, `omitted_mount_count` and `space`.
In TSV, use [the null encoding](../output-columns.md#encode-a-tsv-value) when there are no notes.
