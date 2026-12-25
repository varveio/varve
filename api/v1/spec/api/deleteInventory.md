# deleteInventory: rules

The checks, in this order:

1. the inventory (`INVENTORY_NOT_FOUND`);
2. one that is `pending`, `running` or `canceling` is refused
   with `INVENTORY_ACTIVE`: cancel it first;
3. the one in use is refused with `INVENTORY_IN_USE`: put
   another in use, or none ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id)), first.

A listing that has stopped is settled first (`createInventory`,
[*Who carries the listing*](createInventory.md)), so check 2 is never about an
inventory that nothing is listing any more.

There is no `force`. **What goes,** in one transaction: the
inventory's row; and for a managed one the registration of its
folder in Varve's record, with whatever is written on that
path. After the transaction commits, the inventory's folder is
emptied of what Varve's lister wrote in it: the listing's
manifest, the files the manifest names, and the lister's own
working files, all of which the lister knows by name.
For an inventory that a folder or prefix refresh has
versioned, this also removes the manifests and listing files
retained for its earlier and current versions. The folder is
removed when that leaves it empty. The folder of a copy of a
listing a client committed is emptied the same way: its manifests and
the parts they name. A file or folder
that something else put there is not Varve's: it stays, and
the inventory's folder with it. **What is never touched:** the
files of an inventory whose `files_kept` is `in_place`; the
listing an inventory was copied from; anything in
the storage; and every observation, which still names the
inventory it was read from. The storage's own folder in
Varve's record stays, registered, until the storage is
removed.

The answer is the inventory as it was just before, which is why
this is a 200 and not a 204. Its ID is not used again.
