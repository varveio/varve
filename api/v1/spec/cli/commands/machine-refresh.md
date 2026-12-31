# varve machine refresh: rules

The command reports each Filesystem’s listing from the machine refresh answer.

## The machine VARVE_MACHINE names

Without MACHINE, through an endpoint, when `VARVE_MACHINE` names another machine than the server's own, the command calls no `refreshMachine`.
For each Filesystem of that machine from `listStorage`, those without a slug first in ID order, then by slug, it lists the disk on this machine and [sends the listing](../sending-a-listing.md), as `refresh` of a root does ([*The listing of a storage on the client*](../one-command-one-operation.md#the-listing-of-a-storage-on-the-client)), one after another.
It prints a `MachineRefresh` it makes of the inventories that `commitInventory` recorded, as they ended: an item with the inventory, or with the error when the disk is not here or its listing failed.
`--no-wait` is refused (`INVALID_REQUEST`), since no listing is left to the server. A machine the record does not have is `MACHINE_NOT_FOUND`.
A read-only server (`Server.read_only` of `getRecord`) is refused with `READ_ONLY`, reason `operation`, made by the command line, before any disk is listed, as `inventory create` and `refresh` of a root refuse it.
An item whose disk is not found here as its Filesystem is recorded has the error [*A disk of the machine VARVE_MACHINE names*](../errors-paths.md#a-disk-of-the-machine-varve_machine-names) gives it; an item whose listing the server refused keeps that refusal's `request_id`.

## The inventory rows

For each item with an inventory, use the row of `inventory list` as `inventory create` prints it at command end.
Use the inventory the command waited for, or the inventory the operation returned with --no-wait. Make no further read for a row.

When an item's `inventory` is null, omit its row.
As with `table`, write `error: ` and that item's error sentence to standard error, and return exit code 1.

## The Filesystem result lines

Use the order of the items in the answer. Begin each line with the Filesystem's slug and `: `.
Append the inventory's line as [`inventory create`](inventory-create.md#the-inventory-line) prints it, or `error: ` and the item's error sentence.
