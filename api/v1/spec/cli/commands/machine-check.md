# varve machine check: rules

- Without MACHINE, the command asks `getRecord` for the record's own machine.
  If there is none, it creates none and reports `MACHINE_NOT_FOUND`. The
  diagnostic says the record has no machine yet, names
  `varve machine edit --slug SLUG`, and the command exits with status 1.

## The machine VARVE_MACHINE names

Without MACHINE, through an endpoint, when `VARVE_MACHINE` names another machine than the server's own, the command reads `listStorage`, checks each Filesystem of that machine that requires its marker on this one, and answers as `checkMachineFilesystemMarkers` would.
It opens a network mount too, as every read of such a disk does, so `unchecked` is empty.
When none requires its marker, `eligible_count` is 0, and a note on standard error says that no Filesystem of the machine requires its marker.
A machine the record does not have is `MACHINE_NOT_FOUND`.

## The Filesystem check lines

1. For each item in `unreachable`, print the Filesystem's slug, its `path` and its `reason` in words.
2. For each item in `unchecked`, print its slug, its `path`, `not checked` and its `kind`.
