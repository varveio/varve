# varve machine check: rules

- Without MACHINE, the command asks `getRecord` for the record's own machine.
  If there is none, it creates none and reports `MACHINE_NOT_FOUND`. The
  diagnostic says the record has no machine yet, names
  `varve machine edit --slug SLUG`, and the command exits with status 1.

## The Filesystem check lines

1. For each item in `unreachable`, print the Filesystem's slug, its `path` and its `reason` in words.
2. For each item in `unchecked`, print its slug, its `path`, `not checked` and its `kind`.
