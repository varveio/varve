# varve cloud-account list: rules

- When the record has no cloud account, exit 0. With `table` and `wide`: the note `no cloud accounts` with the step `to add one: varve cloud-account add NAME --provider PROVIDER`. The note and its steps are on standard error, and standard output stays empty. `tsv` prints its header row, and nothing with `--no-header`; JSON prints the answer whole; with either the note is not printed.
