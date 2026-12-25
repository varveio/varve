# removeStorage: rules

On success, Varve returns the storage as it was and a count of what went with it. That is why the response is a 200 and not a 204.

## Which paths count

Count every registered path of the storage but three kinds.
The root does not count, whatever is written on it: it is the storage's own description and tags.
An automatic registration (`Path.registration_method` other than `manual`) does not count: an inventory analysis registered it, not a person.
A path that is Varve's alone does not count either.
For this exception, the path must be one of the folders Varve itself registers: the folder that holds its record, and its own folders inside it.
It must have no description but the one Varve gave it, and no tag or attribute but those whose keys begin `varve.`.

Judge what is written on the path when removal is asked for.
Such a non-root folder counts while it carries a description, a tag or an attribute that a request wrote.
It is Varve's alone again once the last of them is removed.
A request that registers such a folder while it is Varve's alone and gives nothing to write is a repeat ([`registerPath`](registerPath.md)).
It records nothing, and the path stays Varve's alone.

Every other path at or under the record folder was registered by a request and counts, with or without anything written on it.
The refusal's `path_count` and the answer's `path_count` use this same count. A refusal changes nothing.

## Its inventories

Before checking for an active inventory, settle a listing that stopped because its process ended ([`createInventory`, *Who carries the listing*](createInventory.md#who-carries-the-listing)).
Such a stopped listing does not refuse the removal.

If the storage has an inventory `pending`, `running` or `canceling`, refuse with `INVENTORY_ACTIVE`, with `force` and without it.
This refusal comes before `STORAGE_NOT_EMPTY`. Cancel the active listing first ([`cancelInventory`](../../openapi/paths/inventories-by-inventory-cancel.yaml)).

In both refusal and answer, `inventory_count` counts every inventory of the storage, whatever its `origin` and its status, whether it lists the whole storage or one prefix.

## What goes

On success, Varve removes these rows in one transaction:

- The storage and its slug.
- Its root, with the description and tags written there.
- Every path registered in it, counted or not, with its description, tags, attributes and observation.
- The rows of its inventories.
- The registrations of the storage's own folder and the inventory folders in it, with whatever is written on them, from whichever Filesystem holds Varve's record.

After the transaction commits, Varve deletes the listing files it keeps for those inventories, and the storage's [drop-offs](reserveDropOff.md#what-becomes-of-the-files).
They are under the record's home in `inventories/{storage ID}`, the storage's own folder, in the folder of each inventory whose [`files_kept`](schemas/Inventory.md#files_kept) is `in_record`.
See [`updateStorage`, *Varve's folders for inventories*](updateStorage.md#varves-folders-for-inventories).

After commit, Varve empties each such folder as [`deleteInventory`](deleteInventory.md) empties one. It deletes the listing's files there and nothing else.
Varve removes an inventory folder when that leaves it empty, and then the storage's own folder when empty.
A file or folder that something else put there stays, with the folders above it.

The storage's ID is not used again; its slug is free.

## What is never touched

Varve leaves every file, folder and object in the storage alone except for its own listing files.
It deletes those under the record's home, also when the home is in the Filesystem being removed.

Varve deletes its own copy of a listing. The listing it was copied from stays where it is.
So do the files of an inventory whose `files_kept` is `in_place`.
The answer lists those in `in_place_inventory_locations`: it gives the `location` of each, in the order the inventories were recorded.

A Filesystem's marker stays on the disk. The answer gives the marker's path.
Adding a disk that still carries the marker of a removed Filesystem gives `MARKER_CONFLICT` with `unknown_id` until a person removes the file.

A Bucket's cloud account stays, and so does a machine whose last Filesystem goes.

## When the removed Filesystem holds Varve's record

Every path registered in this Filesystem goes.
That includes the registrations of the folders of other storages' inventories, which are rows of this Filesystem ([`updateStorage`, *Varve's folders for inventories*](updateStorage.md#varves-folders-for-inventories)).

Nothing else of another storage changes. Its inventories keep their rows, statuses and files, and the one in use stays in use.
Varve deletes no file under `inventories` but this Filesystem's own listing files.
Adding the Filesystem again registers the folders then due, as [`updateStorage`](updateStorage.md#varves-folders-for-inventories) says.

These inventory folders are among the folders Varve itself registers in the Filesystem that holds the record. [Which paths count](#which-paths-count) applies to their paths.
Such a folder does not count while it carries only Varve's metadata. It counts while it carries something a request wrote.
