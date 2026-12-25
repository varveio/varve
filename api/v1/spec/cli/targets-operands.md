# Storage, machine, account, inventory and import operands

The operand determines whether the CLI looks up an entity, or names a path or a URI to read.

## Read a slug or ID

| Operand | Accepted spelling |
|---|---|
| STORAGE or MACHINE | A bare slug or ID, optionally followed by one `:` as in the printed root `work:`. |
| CLOUD_ACCOUNT | A bare slug or ID, or the [account name](#look-up-a-cloud-account-by-name). |
| INVENTORY | Only an inventory ID (`inv_…`). An inventory has no slug. |

The command `varve storage show data` names the storage even if a local folder has that name.

## Use a printed Filesystem root as STORAGE

STORAGE also accepts `machine:/path`, with the machine slug or ID and the path of its mount, as in `varve storage show mac:/System/Volumes/Data`.
The CLI places the path as it would a [machine-qualified TARGET](targets-forms.md#read-the-rest-of-a-qualified-target).

| Placement of the machine path given as STORAGE | Result |
|---|---|
| Filesystem root | Send the Filesystem's ID. |
| Below the root | Return `INVALID_REQUEST` with `PATH is inside the Filesystem ROOT, not its root` and the step `to name the Filesystem: ROOT`. |
| No containing Filesystem | Return `STORAGE_NOT_FOUND` as for a TARGET. |

## Use a Bucket URI as STORAGE for inventory commands

For `inventory` commands, STORAGE also accepts a Bucket URI as `storage add` reads one, as in `varve inventory create s3://example-results`.
The CLI reads `listStorage` and sends the ID of the Bucket recorded with that URI.

A URI with a key after its bucket or container cannot serve as STORAGE. A Bucket URI with no key that names no recorded Bucket gives `STORAGE_NOT_FOUND`.

## Look up a cloud account by name

CLOUD_ACCOUNT also accepts the account's name, as in `varve cloud-account show 'Lab AWS'`.
The CLI does not read a name containing `/` or `:`. Use that account's slug or ID.

1. Look for the word as a cloud account slug or ID first.
2. If neither matches, compare only a word without a slash or colon. Match it exactly with the `name` of every cloud account using `listCloudAccounts`.
3. For a name lookup, use the account if exactly one name matches. Zero or multiple matches give `CLOUD_ACCOUNT_NOT_FOUND`, as for any word that names no account.

## Read a PATH or import LOCATION

PATH (the operand of `storage
add`, and `--path`) denotes a path on the server's machine. The CLI makes a relative PATH absolute against the working directory as for a [local TARGET](targets-local.md#resolve-a-local-path).

A `file://` URI supplies its absolute path. The path map does not apply to PATH.

The source for `inventory import` is its LOCATION. A listing can come from a path or any of the three cloud URI schemes, whatever the storage is.

| LOCATION form | What the command reads after the signature check |
|---|---|
| Word that begins with `s3://`, `gs://` or `az://` | Nothing: it sends the URI exactly as typed, and the server reads it. Never join it to a folder. |
| Other word allowed by the [scheme and signature rules](targets-uris.md#recognize-a-scheme) | A folder on the machine where the command runs. Make it absolute as for PATH. |
