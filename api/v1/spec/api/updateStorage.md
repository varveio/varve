# updateStorage: rules

A patch can rename a storage, change an Azure container's pricing or record a Filesystem's new mount path.

## A Bucket this server does not change

A Bucket takes no patch here if this server does not know its protocol or a stored setting, as a later release may have recorded.
Varve refuses a patch of such a Bucket, even a new slug alone, with `INVALID_REQUEST` and no `field` before writing anything.
Writing its settings again would lose what this server cannot read.
A patch that gives `inventory_id` may be answered first by the refusals of that member ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id)).
Such a Bucket is removed as any other is ([`removeStorage`](removeStorage.md)).

## A new slug

A new slug changes the handle. The storage keeps its ID, its registered paths, their observations and its inventories.
The descriptions, tags and attributes people wrote on the paths stay as they are.

Varve rewrites the tag `varve.storage_slug`, set directly on the storage's own folder, inside the record in the same transaction as the rename.
The inventory folders beneath that folder inherit the tag and show the new value from then on.
A Filesystem given its first slug gets the tag there in the same way. No reader sees the old slug there beside the new one.

The old slug stops naming the storage at once and is free for another.
A slug in use is `SLUG_IN_USE`; the storage's own slug again changes nothing.
A Filesystem that has no slug can be patched without being given one. A `slug` cannot be null, so a slug once given is changed and never removed.

## Root metadata, container attributes and cloud account

The storage's `description` and `tags` are its root path's values, the same ones [`getPath`](../../openapi/paths/storage-by-storage-path.yaml) shows for the empty path.
Every path in the storage inherits a tag set here.
[Descriptions and tags](tags-and-descriptions.md) gives their rules.

By contrast, the storage's `attributes` describe the storage container itself: they are never inherited by paths and are distinct from attributes set on the root path `""`. `storage edit --tag` continues writing tags on the root path `""`, while `--attr`, `--attr-json`, `--add-attr` and `--remove-attr` edit the storage container's own `attributes`.

Varve checks `cloud_account_id` by the rule in [`Storage.cloud_account_id`](schemas/Storage.md#cloud_account_id) that [`addStorage`](addStorage.md) applies too.

## A new reader

Varve refuses to change a Bucket's `reader` from `server` to `client` with `INVENTORY_ACTIVE` while an inventory of the Bucket is `pending`, `running` or `canceling`: the server is still listing it with its own credentials. The change can be made once that listing has ended or was [canceled](../../openapi/paths/inventories-by-inventory-cancel.yaml).
Varve checks this after the form of the body and before the rules of the patch's other members. A listing that has stopped is settled first ([*Who carries the listing*](createInventory.md#who-carries-the-listing)).

## Options and pricing settings

`options` sets each option given a value and removes each given null, so that its default applies again.
Null for `options` itself is refused, and so is null for an option the protocol requires.
An option left out stays as it is.

`pricing_settings` does the same for its members. Null for `pricing_settings` itself removes them all.

A member that does not belong to the Bucket's protocol is refused with `INVALID_REQUEST` and the field that names it, null included.
Varve applies the patch to what is recorded and checks the result by [the rules a new Bucket's options follow](schemas/BucketOptions.md).
Those rules say which options never change.

A Bucket takes no `filesystem`, and a Filesystem takes neither `options` nor `pricing_settings`: each is refused with `INVALID_REQUEST`.

## Every container of a storage account

The pricing settings of an Azure container are `pricing_settings.region`, `pricing_settings.account_kind` and `pricing_settings.redundancy`.
Each container owns its pricing. A patch changes the container it names.

With `all_containers` true, the same call also writes the named container's three pricing values as they stand after the patch.
It writes them on every other Bucket in the record that is a container of the same storage account, the first part of its `uri`.
The writes form one transaction: all succeed or none do.
Apart from those three pricing settings, nothing reaches another container: a slug, a description, tags and every other member of the patch are the named storage's alone.
With `all_containers` true and no `pricing_settings`, the call writes the named container's existing pricing on the others.

For storage that is no Azure container, `all_containers=true` gives `INVALID_REQUEST` with the field `all_containers`, as for a member that does not belong to its protocol.
With the parameter true, another container of the same account may [take no patch here](#a-bucket-this-server-does-not-change). In that case Varve refuses the request as a patch of that container and writes nothing.
The answer is the storage named, as without the parameter; `listStorage` shows the others.

## Moving a Filesystem

Moving a Filesystem (`filesystem.path`) records that the same disk is now mounted at another path of its machine.
It is the one way a Filesystem's place changes; adding never moves one.
Registered paths keep their paths inside the Filesystem, and nothing on the disk is written.
The checks come in this order, and the first that fails decides the answer:

1. Refuse a Filesystem of another machine with `ON_OTHER_MACHINE` before looking at anything on the server's disks. Only the machine that has the disk can say where it is mounted.
2. The new path must be the top of a mount (`NOT_A_MOUNT`).
3. The Filesystem's own recorded path is no move: nothing changes and nothing more is checked.
4. If another Filesystem of the machine is recorded at that path, refuse with `STORAGE_CONFLICT`, whatever marker is there. The details name that Filesystem and the field `filesystem.path`.
5. The marker at the top of the new mount decides the rest, by the table in [`addStorage`](addStorage.md#the-marker).
   With the Filesystem's own marker, make the move and require its marker from then on.
   Another Filesystem's marker, an unknown ID or an unreadable file gives `MARKER_CONFLICT` with that reason.
   For `recorded_elsewhere` the details name the Filesystem the marker names, not the one being moved.
   With no marker, refuse a Filesystem that requires its marker with `MARKER_CONFLICT` and the reason `missing`.
   With no marker, move a Filesystem that requires none on the caller's word.
6. If the volume at the new mount has an ID, and it is not the Filesystem's recorded `volume_id`, refuse with `INVALID_REQUEST` and the field `filesystem.path`, whatever marker is there. It is another disk.
   When either ID is not known, nothing is compared.
   For a disk that replaces the recorded one, mount it at the recorded path with the Filesystem's marker and add it there again ([The marker](addStorage.md#the-marker)).

A move also reads the boot volume group at the new mount, and records it as `boot_volume_group` in place of the one recorded before, or null when that mount has none.
It records the ID of the volume there as `volume_id` when the Filesystem had none.

## Varve's folders for inventories

Varve keeps the inventories it lists itself in the record's home, under `inventories`.
Every storage that has had a managed inventory has a folder named by its storage ID. Inside it, each managed inventory has a folder named by its inventory ID.
[`createInventory`](createInventory.md) makes an inventory's folder.
Varve registers these folders as [its own paths](wire-rules.md#varves-own-paths) in the Filesystem that holds its home and writes these keys on them.

| Folder under the home | When Varve registers it in the Filesystem holding the home | Keys on that folder |
|---|---|---|
| `inventories` | With the first storage's own folder beneath it | Tag `varve.contents` = `inventories` |
| `inventories/{storage ID}`, the storage's own folder | With the first inventory folder beneath it | The storage folder tags below |
| `inventories/{storage ID}/{inventory ID}`, a managed inventory's folder | When the inventory first ends, in whichever of the four statuses | Tags and attribute below |

Varve writes these tags on the storage's own registered folder:

| Storage the folder is about | Tag |
|---|---|
| Every storage | `varve.storage_id` |
| Storage that has a slug | `varve.storage_slug` |
| Every storage | `varve.storage_kind`, which is `filesystem` or `bucket` |
| Bucket | `varve.protocol`, its `protocol` as [`Storage`](../../openapi/components/schemas/Storage.yaml) shows it |
| Filesystem | `varve.machine_slug`, the slug of its machine |

On a managed inventory's registered folder, the tag `varve.in_use` is `true` or `false`.
The tag `varve.inventory_status` is the inventory's `status` as [`InventoryStatus`](../../openapi/components/schemas/InventoryStatus.yaml) spells it.
The attribute `varve.inventory_id` is the inventory's ID.

The inventory folders beneath a storage's own folder inherit its tags, as any tag is inherited.
The transaction that changes what each key says keeps the key current:

- A rename here updates `varve.storage_slug` on the storage's own registered folder.
- [`updateMachine`](updateMachine.md) updates `varve.machine_slug` on the registered storage folders of that machine's Filesystems.
- Varve updates `varve.in_use` on the registered inventory folder wherever an inventory is put in use or taken out of it.
- Varve updates `varve.inventory_status` wherever the status of an inventory with a registered folder changes, [`resumeInventory`](resumeInventory.md) included.

Varve registers a folder with the first observation that [`registerPath`](registerPath.md) describes.
An inventory kept in place has no folder in the record and no such path. The folder of a copy of a listing a client committed ([`commitInventory`](commitInventory.md)) is not registered.
An inventory folder's registration goes with the inventory ([`deleteInventory`](deleteInventory.md)).
A storage's own folder registration goes with the storage ([`removeStorage`](removeStorage.md)).

### Which Filesystem owns the registrations

These paths are rows of the Filesystem that holds the home, whichever storage the folders are about. Nothing else depends on those rows.
While no Filesystem of the record holds its home, none of these paths exists.
Inventories are still listed, put in use and deleted. Their folders are still made and deleted in the home.
Only the registrations and their `varve.` keys are missing.

Removing the Filesystem that holds the home removes these rows with every other path of it ([`removeStorage`](removeStorage.md)).
The inventories of the other storages keep their rows, the one in use stays in use, and their folders and files stay in the home.

Adding a Filesystem that holds the home registers every path then due with the rest of Varve's own paths. The call writes the keys as the record stands at that moment.
These are the folders due on that call:

- The folder of every managed inventory of the record that has ended.
- The own folder of every storage with an ended managed inventory in the record.
- `inventories` when the record has any ended managed inventory.

What a person had written on a row that was removed is not brought back.
