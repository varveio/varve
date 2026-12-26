# Bucket refreshes

The path determines which keys a Bucket observation describes.

## A Bucket's path

A path ending in `/` is a key prefix. The read lists every key that begins with it.

| Bucket path and keys present | Path kind |
|---|---|
| Prefix, keys beginning with the prefix but none equal to it | `prefix` |
| Prefix, both an exact key and longer keys beginning with the prefix | `object_and_prefix` |
| Prefix, the only matching key is the prefix itself | `object` |
| Prefix, no key begins with it | `absent` |

Any other path names one key, whatever longer keys begin with it: `refreshPath` takes its path exactly as given ([*A Bucket path without its final slash*](wire-rules.md#a-bucket-path-without-its-final-slash)).
It is an `object` when an object has exactly that key, otherwise `absent`.

## Choose credentials for a live read

Varve holds no provider credentials.
A live Bucket read uses no credentials with `anonymous` or when [`Storage.anonymous`](schemas/Storage.md#anonymous) is true.
Otherwise the read uses the credentials the provider's own tools would find on the server's machine.
An option of class `credential_ref` names which of them: `profile` for S3, or `token_env` for Vercel Blob.
An S3 Bucket with no `profile` uses the profile of its cloud account, when it has one.
[`Protocol.credentials`](../../openapi/components/schemas/Protocol.yaml) says where each protocol looks.

### Azure credentials

A credentialed read of an Azure container uses the first of these that the server's environment holds when the read is made:

1. A shared access signature in `AZURE_STORAGE_SAS_TOKEN`.
2. An account key in `AZURE_STORAGE_KEY`.
3. Entra ID through the Azure SDK's default chain: its own environment variables, a workload or managed identity, or a login of Azure's command line.

A shared access signature and an account key belong to one storage account.
A server has one environment, and uses them for every Azure container it reads, so a container of another storage account refuses the read (`access_denied`).
A server that reads containers of several storage accounts uses Entra ID.

### A read the provider refuses

When the provider refuses or cannot be reached the answer is `STORAGE_UNREACHABLE` with its reason, and nothing is published.
Credentials that are not found on the server's machine, or that cannot be loaded, are a refusal like the provider's own, with the reason `access_denied`, whichever the provider is.

## What the lister does not read

### Azure containers

An Azure container is read as an S3 or GCS Bucket is, whether the namespace of its storage account is flat or hierarchical (Data Lake Storage Gen2).
In a hierarchical namespace a directory is an object of its own: its key ends in `/`, its size is what Azure reports, usually zero, and every object count includes it.

- A path that ends in `/` includes the directory's own object, so an empty directory is an `object`, and one that is not there is `absent`.
- A path without the final `/` that names a directory is `absent`: no object has that key.

The lister asks which namespace the account has before it lists anything, with the credentials of the read.
Where it cannot tell (as when an anonymous caller is refused that answer) and the container's option `assume_flat` is not set, a live refresh of a key prefix (a path that ends in `/`) returns `STORAGE_NOT_LISTABLE` and publishes nothing.
A path that names one key is looked up and not listed. The lookup needs the namespace only where the key holds a blob marked as a directory.

An account can be upgraded from a flat to a hierarchical namespace.
Where the inventory in use was listed before that, a live refresh observes the path and does not write it into the inventory ([*What a read publishes*](refreshPath-publication.md#what-a-read-publishes)).

[`createInventory`](createInventory.md) says how a listing of the whole container ends.
[`listEntries`](listEntries.md) has a limit of its own for one level.

### S3 directory buckets

S3 lists a directory bucket's keys in an order other than byte order. The lister does not read these buckets (S3 Express One Zone, names ending in `--x-s3`).
A live refresh of any path of an S3 directory bucket returns `STORAGE_NOT_LISTABLE` before asking the provider anything, for a key prefix or one key alike.
So does a live `listEntries` of any level of that bucket.
`createInventory` says how a listing of the whole Bucket ends.
Such a Bucket may be added and registered in, and is read from an inventory that was imported.

### Buckets with an unknown protocol or stored setting

The server has no lister for a Bucket whose protocol or a stored setting it does not know. A later release may have recorded either.

A live refresh of any path of such a Bucket returns `STORAGE_NOT_LISTABLE` before asking the provider anything.
A live `listEntries` of any level of such a Bucket gives the same refusal before contacting the provider.
So does [`createInventory`](createInventory.md) for such a Bucket.
For these refusals, `protocol` is as [`Storage.protocol`](../../openapi/components/schemas/Storage.yaml) shows it, as stored only for a protocol this server does not know.

If the server knows the protocol, it reads the Bucket from inventory like any other Bucket, whatever stored setting it does not know.

A Bucket whose protocol this server does not know cannot be read from inventory either.
For such a Bucket, [`commitInventory`](commitInventory.md) returns `STORAGE_NOT_LISTABLE`.
A [`queryPaths`](../../openapi/paths/paths-query.yaml) reads no inventory, and answers for such a Bucket's paths from the record ([`PathGroup`](schemas/PathGroup.md)).
A refresh from such a Bucket's inventory in use returns `INVENTORY_NOT_USABLE` with the reason `unreadable`.
From that inventory, [`getUsage`](getUsage.md) returns `INVALID_REQUEST`.
A [`listEntries`](listEntries.md) from that inventory returns the same error.
