# varve storage check: rules

An operand that begins with the scheme of a Bucket protocol is a URI, also when the record holds that Bucket. Any other operand is STORAGE, which takes none of the command's own flags. A Filesystem of a machine is refused with `INVALID_REQUEST`, and a remote or import-only Filesystem with `STORAGE_NOT_LISTABLE`.

## The check line

When `reachable`, print `LABEL can be read`. Otherwise print `LABEL cannot be read: ` and the words for `reason`. LABEL is the slug of a recorded Bucket, or the URI.

| Reason | Words |
|---|---|
| `access_denied` | The [unreachable storage sentence](../errors-storage.md#the-unreachable-storage-sentence) of a signed or anonymous Bucket read, without its last period. When the command itself read the Bucket with credentials: `access was denied or this command found no credentials for it`. |
| `not_found` | `the provider has no such bucket` |
| `host_not_found` | `its host was not found, so its address or a setting is likely wrong` |
| `network` | `the provider did not answer` |
| `region_redirect` | `the bucket is in another region` |
| `not_listable` | `varve does not list a Bucket of this kind` |
| Any other | The reason as the server gives it. |

The line is on standard output, also when the Bucket cannot be read. A Bucket read with credentials at a plain HTTP endpoint gets the note of [`storage show`](storage-show.md).

## The suggested options step

When `suggested_options` is not empty, FLAGS are the flags that set its members, each with its value.

| Operand | Step |
|---|---|
| STORAGE | `to fix it: varve storage edit SLUG FLAGS` |
| A URI | `to use it: add FLAGS` |

## A Bucket the client reads

Through a server that leaves a Bucket to its clients ([`Storage.reader`](../../api/schemas/Storage.md#reader)), the command reads the Bucket with its own credentials. It does so for a recorded Bucket with the reader `client`, and for a URI when the server refuses `checkNewStorage` with the reason `client_reader`.

The command refuses such a recorded Bucket as the server would: with `READ_ONLY` through a read-only server, and with `INVENTORY_REQUIRED` when `live_listing` is off.
