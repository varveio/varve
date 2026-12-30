# updateMachine: rules

**A new slug** changes the handle. The machine's ID, its
Filesystems, their registered paths and everything people wrote
stay as they are, and the old slug is free at once. One thing
follows the slug, because Varve wrote it: the tag
`varve.machine_slug`, on every folder inside Varve's record that
carries it, is rewritten in the same transaction as the rename,
and a folder that inherits the tag shows the new value from then
on. No reader sees the old slug there beside the new one. A slug
in use is `SLUG_IN_USE`; the machine's own slug again changes
nothing.

**`description` and `tags`** are the machine's own. They are not
written on any path, and no Filesystem or path of the machine
inherits them. [Descriptions and tags](tags-and-descriptions.md) gives their
rules.

The folders that carry `varve.machine_slug` are the own folders,
inside Varve's record, of those of the machine's Filesystems
that have had a managed inventory. `updateStorage` lists every
folder Varve registers there and what it writes on each
([*Varve's folders for inventories*](updateStorage.md)); the inventory folders
beneath a Filesystem's own folder inherit the tag.
