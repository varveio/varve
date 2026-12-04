# varve inventory use: rules

- `-o json` prints the `Storage`, which is what `updateStorage` answers.

- An imported listing of one prefix is put in use as a listing of the whole storage is
  (`importInventory`, [*Its use*](../../api/importInventory-record.md#its-use)),
  and takes its place: `ls`, `du` and
  the browser then read the one folder or key prefix it lists, and
  `varve inventory use` of the listing of the whole storage switches back.

## The inventory in use

Use `inventory_use` from the returned storage. Read nothing again.
Under the receipt, take only these lines of `storage show`: `Inventory location:`, `Inventory digest:`, `Inventory published:`, `In use since:`, and `Volume space:` when present.
Use the order and rules of [`storage show`](storage-show.md). Include no other line of `storage show`.

For example, `varve inventory use inv_d6jd41gfctc5g3p2m7j0` prints `Using inv_d6jd41gfctc5g3p2m7j0 for work`.
The lines below it are `Inventory location:`, `Inventory digest:`, `Inventory published:`, `In use since:`, and, for a Filesystem whose listing measured it, `Volume space:`.
