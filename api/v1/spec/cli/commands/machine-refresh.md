# varve machine refresh: rules

The command reports each Filesystem’s listing from the machine refresh answer.

## The inventory rows

For each item with an inventory, use the row of `inventory list` as `inventory create` prints it at command end.
Use the inventory the command waited for, or the inventory the operation returned with --no-wait. Make no further read for a row.

When an item's `inventory` is null, omit its row.
As with `table`, write `error: ` and that item's error sentence to standard error, and return exit code 1.

## The Filesystem result lines

Use the order of the items in the answer. Begin each line with the Filesystem's slug and `: `.
Append the inventory's line as [`inventory create`](inventory-create.md#the-inventory-line) prints it, or `error: ` and the item's error sentence.
