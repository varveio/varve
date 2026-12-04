# AzureBlobSettings: rules

It is read as an S3
or GCS Bucket is: live when `live_listing` is on, listed whole
by `createInventory`, and from an inventory, made here or
imported. `refreshPath` says what the lister does not read of
one (*What the lister does not read*).

**Credentials.** Varve holds no Azure credential, and no
member here is one or names one. A read of the container, live
or for a listing, uses what the server's environment holds
when the read is made, the first of these that is there: a
shared access signature in `AZURE_STORAGE_SAS_TOKEN`; an
account key in `AZURE_STORAGE_KEY`; otherwise Entra ID through
the Azure SDK's default chain (its own environment variables,
a workload or managed identity, a login of Azure's command
line). A shared access signature and an account key belong to
one storage account, and a server has one environment: it
uses them for every Azure container it reads, so a container
of another storage account refuses the read (`access_denied`).
A server that reads containers of several storage accounts
uses Entra ID. With `anonymous`, and for a container whose
`Storage.anonymous` is true, a read sends no credentials,
whatever the environment holds; the one exception is a resumed
inventory, which reads in the mode it was started with
(`Storage.anonymous`, `resumeInventory`). When none of the three
is found, or what is found cannot be loaded, the read is refused
as S3's and GCS's are: `STORAGE_UNREACHABLE` with the reason
`access_denied` for a live read, and an inventory that is
`failed` with that reason for a listing.

**How it is priced.** `region`, `account_kind` and
`redundancy` say how the storage account is priced, for the
estimated cost; they are stated together or all null, and each
container holds its own, so changing them on one container
changes no other unless `all_containers` is true
(`updateStorage`).

## Related rules

- [What the lister does not read](../refreshPath-buckets.md#what-the-lister-does-not-read)
