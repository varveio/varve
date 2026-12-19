# varve machine list: rules

- When the record has no machine, exit 0. With `table` and `wide`: the note `no machines yet; the first Filesystem added creates this one` with the step `to name it first: varve machine edit --slug SLUG`. The note and its steps are on standard error, and standard output stays empty. `tsv` prints its header row, and nothing with `--no-header`; JSON prints the answer whole; with either the note is not printed.

## The SLUG column

In a table, append ` (this machine)` to the slug for the record's own machine, identified by `own_machine` from `getRecord`; through a server, append ` (the server's machine)`.
In TSV print the slug alone.
