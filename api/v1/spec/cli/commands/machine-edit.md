# varve machine edit: rules

The receipt shows the machine after the edit.

## The machine VARVE_MACHINE names

Without MACHINE, through an endpoint, when `VARVE_MACHINE` names another machine than the server's own ([*The machine a command runs on*](../one-command-one-operation.md#the-machine-a-command-runs-on)):

- A `--slug` that is no machine's slug is refused before any request as `updateMachine` refuses it: `INVALID_REQUEST` with `field` `slug`, made by the command line.
- A `--slug` that is neither the name the variable gives nor that machine's slug is refused before any write: `INVALID_REQUEST` with `field` `slug`, made by the command line. The sentence says which machine the variable names; the steps set `VARVE_MACHINE` to the new slug and, when the machine is recorded, rename it with `varve machine edit MACHINE --slug SLUG`. The command never renames the machine the variable names.
- The patch never holds `slug`, so an edit never renames the machine, even one another client renamed meanwhile.
- When the record has that machine, the command sends the patch with `updateMachine`; with `--slug` alone the patch is empty, and the command sends none and prints the machine as `getMachine` answered it.
- Otherwise the command calls `addMachine` with the slug the variable gives, the description and the tags set, and prints the `Machine` it answers. A tag removal is checked before, as `updateMachine` checks its key (`INVALID_KEY`, made by the command line). A variable that holds an ID names no machine to create: `MACHINE_NOT_FOUND`.
- When `addMachine` finds the machine recorded already, or answers `MACHINE_CONFLICT` for it, another client recorded it meanwhile: the command reads `getRecord` again and sends the whole patch to the machine found with `updateMachine`, its tag removals included. When that machine became the server's own, the command edits it as the server's own and no longer takes it as the machine it runs on.

## Edited machine details

Use the machine the operation returned and the detail lines of `machine show`. No further read is needed.
For example, `varve machine edit --slug devbox` prints `Updated devbox`.
Below it come `Slug: devbox`, `ID: mch_d6jc2s8fctc5g3p2m7hg` and the other lines of `machine show`.
