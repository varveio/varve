# varve machine check: rules

- Without MACHINE, the command asks `getRecord` for the record's own machine.
  If there is none, it creates none and reports `MACHINE_NOT_FOUND`. The
  diagnostic says the record has no machine yet, names
  `varve machine edit --slug SLUG`, and the command exits with status 1.

## The machine VARVE_MACHINE names

Without MACHINE, through an endpoint, when `VARVE_MACHINE` names another machine than the server's own, the command reads `listStorage` and answers as `checkMachineFilesystemMarkers` would for that machine.
A Filesystem added through a server does not require its marker, so the answer has `eligible_count` 0 and empty lists, and a note on standard error says that no Filesystem of the machine requires its marker.
One that does is refused with `NOT_IMPLEMENTED`: the command does not check it on this machine yet.
A machine the record does not have is `MACHINE_NOT_FOUND`.

## The Filesystem check lines

1. For each item in `unreachable`, print the Filesystem's slug, its `path` and its `reason` in words.
2. For each item in `unchecked`, print its slug, its `path`, `not checked` and its `kind`.
