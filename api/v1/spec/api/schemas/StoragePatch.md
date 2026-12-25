# StoragePatch: rules

A common-only patch omits both selectors. A patch with
`settings` requires `kind` and, for a Bucket, a known `protocol`,
as on create. A Filesystem must omit `protocol` entirely. These
selectors assert the target's kind and protocol and select the
matching schema from `StorageSettingsPatch`. A selector that
does not match the target is refused with `INVALID_REQUEST`,
even with empty settings. Unknown or null selectors, selectors
without settings, and settings that do not match the selected
schema are also refused with `INVALID_REQUEST`.
Inside `settings`, absent members stay unchanged and explicit
null is taken only where the selected patch schema allows it.
The target's kind and protocol are checked in the transaction
that applies the settings and common edits together.

## inventory_id

**Putting an inventory in use.** The checks, in this
order: the ID names an inventory (`INVENTORY_NOT_FOUND`);
it is an inventory of this storage (`INVENTORY_NOT_USABLE`
with the reason `other_storage`); it is `completed`
(`not_completed`), after a listing that has stopped was
settled (`createInventory`, *Who carries the listing* in
spec/api/createInventory.md);
its listing can be opened where it is, as the listing that
was recorded, and its figures read (`unreadable`;
`Storage.inventory_id` says what is checked), within the memory a
read keeps for the key indexes of its files (`index_too_large`); and, last,
for a Filesystem that expects its marker, its root is still
the volume the listing was taken of: the root, checked as a
read of its disk checks it, is reachable, and, among the
entries directly under the root that record a device, every
one that is not a directory and every directory the listing
entered is on the root's device, and, when there are any,
one is on it (`volume_changed`); a directory on another device that
the listing did not enter may be a mount point. A listing
that records no device at its top level passes that check,
and a Filesystem that expects no marker skips it. Activation
refuses an inventory with `volume_changed` if its recorded
volume ID and the Filesystem's are both known and differ,
regardless of marker requirements.
For an imported listing of one prefix the root keeps its part of
that last check: it is the Filesystem's root that has to
be reachable and the volume expected, and the marker is
looked for there, never in the folder, which need not
hold one. The folder at `scope_prefix` is then placed
again through that root, as the commit placed it
(`commitInventory`, *Place the Filesystem folder* in
spec/api/commitInventory-prefix.md),
and only the comparison with the listing moves to it:
what is said of the entries directly under the root is
said of the entries directly under the folder, against
the folder's device.
A Filesystem listing made elsewhere and not kept to one filesystem
cannot be put in use because its mount points cannot be told from
the tree (`INVENTORY_NOT_USABLE` with `storage_id`, `inventory_id`
and the reason `not_one_filesystem`). A listing of names alone
has no figures to read and is refused as `unreadable`.
The inventory already in use passes
without being read, and nothing changes. For any other,
Varve reads from the listing the figures of every
registered path it lists, which for an imported listing
of one prefix are the paths at and under its
`scope_prefix` and for any other every registered path of
the storage, and then writes in one
transaction, so that a reader sees all of it or none. The
first two checks are made again inside that transaction,
on the record as it then is, so a request that lost a race
with a deletion is refused and writes nothing; and the
inventory that step 1 takes out of use is the one the
record has in use then.

1. the storage's `inventory_id`, and with it `in_use` of
   the two inventories concerned;
2. `varve.in_use` on the folders of the storage's managed
   inventories that are registered: `true` on this
   inventory's, `false` on every other;
3. the observation of every registered path the inventory
   lists, which for a listing of the whole storage is every
   one of the storage,
   the root included, as one read of this inventory that
   serves them all publishes them, by the five rules of
   `refreshPath` (*What a read publishes* in
   spec/api/refreshPath-publication.md). So a path keeps
   an observation that a later read gave it, and no path is
   called `absent` that was registered after the listing
   began. This and an inventory analysis (`analyzeInventory`) are
   the only ways a root gets an observation.
   For an imported listing of one prefix they are the
   registered paths at and under its `scope_prefix`: every
   other registered path of the storage keeps the
   observation it has, still naming the read that gave it.
   For a listing of a whole Bucket of more than 1,000,000
   files (`file_count`) there are none: every path keeps
   the observation it has, and an inventory analysis reads
   them all in one read (*Stored totals* in
   spec/api/getUsage.md).

The paths of step 3 are the ones that rule serves for any
read: those registered when this transaction writes, each
as its row then is, and the five rules are the whole of
it. A path registered while Varve was reading the figures
is one of them and is not passed over: its figures are
read from the listing before the transaction commits, and
it is settled like every other. When the figures cannot be
read the request is refused with `INVENTORY_NOT_USABLE`
and the reason `unreadable`, and nothing changes.

**Null** writes `inventory_id: null`, and `varve.in_use` =
`false` on that inventory's folder, in one transaction.
Every observation stays as it is, still naming the
inventory it was read from. Null on a storage with none in
use changes nothing.

## Related rules

- [Who carries the listing](../createInventory.md#who-carries-the-listing)
- [Storage.inventory_id](Storage.md#inventory_id)
- [Place the Filesystem folder](../commitInventory-prefix.md#place-the-filesystem-folder)
- [What a read publishes](../refreshPath-publication.md#what-a-read-publishes)
