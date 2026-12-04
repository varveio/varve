# Printed addresses

Text output names paths by addresses that callers can type as TARGETs, subject to the exceptions below.

## Print a path in text

Wherever text output names a path, including tables, receipts, errors and next steps, print it as `slug:path` and the root as `slug:`.
In `du`, rows under TARGET print their paths relative to it.
A Filesystem has a slug only when someone gave it one with `storage add --slug` or `storage edit --slug`.

For a Filesystem without a slug, print `machine:/path` with its machine's slug and absolute path on that machine when that address places back at the same path.

| Path or spelling for a Filesystem without a slug | Address to print |
|---|---|
| Filesystem root | Use the mount path, as in `mac:/System/Volumes/Data`. |
| Mac boot volume group with a firmlink path shorter than the mount spelling | Print the shorter path if it places back at the same path in that Filesystem, as in `mac:/Users/dana`. |
| Machine spelling | Print it only if *Placing a machine's path* in [`FilesystemSettings`](../api/schemas/FilesystemSettings.md) returns the same Filesystem and the same internal path. |
| A path that another disk is mounted over | No machine spelling reads back to that path. Print the Filesystem ID followed by the path, as in `fs_d6jc2s8fctc5g3p2m7g0:mnt/x`. |
| Windows machine path | Use that machine's spelling, as in `pc:D:\data`. |

For a Bucket key that begins with `//`, print the key after the Bucket ID if the slug would form a scheme, as in `bk_d6jc2u0fctc5g3p2m7hg://x`. See [how to address a key beginning with `//`](targets-uris.md#address-a-key-beginning-with-two-slashes).

## Use a printed address as a target

Every command accepts the address as a TARGET except when the CLI replaced a character in the printed path.

Type the separate labelled form where the CLI shows one. Use JSON for the exact path. See [hostile names](output-names.md#hostile-names) and [the form to type](output-names.md#the-form-to-type).

A shell needs quotes to read a path containing a space as one word. A next step that prints a command quotes such a path. See [command steps](errors.md#command-steps).

JSON gives `storage_id` and `path`, and `ID:path` is a TARGET too.

## Print an entity name

| Entity | Text output |
|---|---|
| Storage | Print its slug, or its root address for a Filesystem without a slug (`mac:/System/Volumes/Data`). |
| Machine or cloud account | Print its slug. |
| Inventory | Print its ID. |

JSON prints the slug as the operation returns it, with null for a Filesystem that has none.
