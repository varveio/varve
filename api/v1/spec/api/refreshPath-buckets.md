# Bucket refreshes

The path determines which keys a Bucket observation describes.

## A Bucket's path

An empty path or one ending in `/` is a key prefix. The read lists every key that begins with it.

| Bucket path and keys present | Path kind |
|---|---|
| The root, always | `prefix` |
| Non-root prefix, keys beginning with the prefix but none equal to it | `prefix` |
| Non-root prefix, both an exact key and longer keys beginning with the prefix | `object_and_prefix` |
| Non-root prefix, the only matching key is the prefix itself | `object` |
| Non-root prefix, no key begins with it | `absent` |

Any other path names one key, whatever longer keys begin with it: `refreshPath` takes its path exactly as given ([*A Bucket path without its final slash*](wire-rules.md#a-bucket-path-without-its-final-slash)).
It is an `object` when an object has exactly that key, otherwise `absent`.

## Choose credentials for a live read

Varve holds no provider credentials.
A live Bucket read uses no credentials with `anonymous` or when [`Storage.anonymous`](schemas/Storage.md#anonymous) is true.
Otherwise the read uses the credentials the provider's own tools would find on the server's machine.
For a credentialed S3 read, use the profile of [`S3Settings.profile`](../../providers/s3.yaml).
For a credentialed Azure container read, use the credentials [`AzureBlobSettings`](schemas/AzureBlobSettings.md) lists.

When the provider refuses or cannot be reached the answer is `STORAGE_UNREACHABLE` with its reason, and nothing is published.
Credentials that are not found on the server's machine, or that cannot be loaded, are a refusal like the provider's own, with the reason `access_denied`, whichever the provider is.

## What the lister does not read

### Azure containers

An Azure container is read as an S3 or GCS Bucket is, with one limit, which is the lister's.
A storage account with a hierarchical namespace (Data Lake Storage Gen2) lists its keys in an order of its own and each directory twice, and the lister does not walk one.

So a live refresh of a key prefix that is not the root (a path that ends in `/`) of a container in such an account, or in an account whose namespace the lister cannot tell (as when an anonymous caller is refused that answer), returns `STORAGE_NOT_LISTABLE`, and nothing is published: no figure that might be wrong is written.

The root follows `createInventory`: its refresh is no live read ([The root is the whole storage](refreshPath-source.md#the-root-is-the-whole-storage)), so it is not refused here and answers 202.
The lister asks which namespace the account has before it lists anything, with the credentials of the read.

A path that is one key is looked up and not listed, so it is read there as in any Bucket; a directory of a hierarchical namespace is no object.
A container of an account with a flat namespace, which every storage account has unless the hierarchical one was turned on, is read like any Bucket.
[`listEntries`](listEntries.md) has a limit of its own for one level, and [`createInventory`](createInventory.md) says how a listing of such a container ends.

### S3 directory buckets

S3 lists a directory bucket's keys in an order other than byte order. The lister does not read these buckets (S3 Express One Zone, names ending in `--x-s3`).
A live refresh of any non-root path of an S3 directory bucket returns `STORAGE_NOT_LISTABLE` before asking the provider anything, for a key prefix or one key alike.
So does a live `listEntries` of any level of that bucket.
The root follows `createInventory`, as an Azure container's does, and that operation says how its listing ends.
Such a Bucket may be added and registered in, and is read from an inventory that was imported.

### Buckets with an unknown protocol or stored setting

The server has no lister for a Bucket whose protocol or a stored setting it does not know. A later release may have recorded either.

A live refresh of any path of such a Bucket returns `STORAGE_NOT_LISTABLE` before asking the provider anything.
A live `listEntries` of any level of such a Bucket gives the same refusal before contacting the provider.
So does [`createInventory`](createInventory.md) for such a Bucket.
For these refusals, `protocol` is as [`Storage.protocol`](../../openapi/components/schemas/Storage.yaml) shows it, as stored only for a protocol this server does not know.

If the server knows the protocol, it reads the Bucket from inventory like any other Bucket, whatever stored setting it does not know.

A Bucket whose protocol this server does not know cannot be read from inventory either.
For such a Bucket, [`importInventory`](importInventory.md) returns `STORAGE_NOT_LISTABLE`.
A [`queryPaths`](../../openapi/paths/paths-query.yaml) with `group_by` returns the same code when it matches a path of such a Bucket while the Bucket has an inventory in use.
That query answers for no other path.
A refresh from such a Bucket's inventory in use returns `INVENTORY_NOT_USABLE` with the reason `unreadable`.
From that inventory, [`getUsage`](getUsage.md) returns `INVALID_REQUEST`.
A [`listEntries`](listEntries.md) from that inventory returns the same error.
