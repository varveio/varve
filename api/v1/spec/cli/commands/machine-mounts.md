# varve machine mounts: rules

- Without MACHINE the command sends `-` in the machine's place, which on this one route names the record's own machine whether or not the record has one yet (`listMachineMounts`), and makes no read before it. So on a record that has no machine it exits 0, prints the mounts and creates no machine: in JSON `machine_id` is null and every mount's `storage_id` is null, in a table the STORAGE column is empty, and afterwards `varve machine list -o json` still has `total` 0 and no item.

- When a mount listed has `add` and no Filesystem recorded there, `table` and
  `wide` end with a note on standard error, after the table, counting those
  mounts and naming the next step for the first of them:
  `to add a disk: varve storage add PATH`, PATH quoted as a command step quotes
  it ([*Errors*](../errors.md)), except that outside Windows a PATH that holds a
  control character ([*Hostile names*](../output-names.md#hostile-names)) is one `$'…'` word as
  [*The form to type*](../output-names.md#the-form-to-type) writes it, so that a POSIX shell reads the
  path itself and not its escaped text. `tsv` and `json` print no note.

## The SIZE column

When `space` is null use [the unknown figure `—`](../output-human.md#lower-bounds).

## The STORAGE column

In a table, use the Filesystem's slug. Leave the cell empty when no Filesystem is recorded there.

## The NOTES column

Compose the mount details and exclusions from `label`, `docker_volume`, `omitted_reason`, `container_root`, `omitted_mount_count` and `space`.
In TSV, use [the null encoding](../output-columns.md#encode-a-tsv-value) when there are no notes.
