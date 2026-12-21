# Validate an import

The server checks the request and listing before looking for a repeat.

## The order of the checks

1. Check the body (`INVALID_REQUEST`).
2. Look up the storage (`STORAGE_NOT_FOUND`).
3. Check the form of `location` (`INVALID_REQUEST`).
4. Run the [listing checks](#check-the-listing) in order.
5. Only then look up the listing as a [repeat](importInventory-record.md#a-repeat-is-safe).

## What can be imported

The `location` is an absolute path on the server's machine or the URI of a key prefix in an object store.
The URI forms are `s3://BUCKET/PREFIX`, `gs://BUCKET/PREFIX` and `az://ACCOUNT/CONTAINER/PREFIX`.
The server reads a URI with the credentials the provider's own tools would find there.
For an `az://` address those are Entra ID through the Azure SDK's default chain and nothing else: the reader of a listing takes no shared access signature and no account key from the environment, though a live read of a container does ([`AzureBlobSettings`](schemas/AzureBlobSettings.md)).

Any other form is `INVALID_REQUEST`, with `location` as its `details.field`.
A listing of any storage can come from any of the three kinds of address, or from a path.
When the server cannot read an address, for want of credentials or any other reason, it treats the manifest as unreadable (`not_a_listing`).

## Check the listing

The first check that fails refuses the import with `INVALID_INVENTORY` and that `reason`.
A refusal records nothing.

1. `in_varve_store` — `location` is at or under the folder `inventories` of Varve's record. What Varve wrote is never external.
2. `not_a_listing` — The server cannot read the manifest at `location`, or the manifest or a file it names fails the lister's own checks ([*What the server reads*](#what-the-server-reads)). A missing beginning or end time also fails this check.
3. `index_too_large` — Reading the listing for check 2 needs more memory for the key indexes of its files than the server keeps for an import. This says nothing against the listing.
4. `digest_mismatch` — The manifest's digest is not `expected_manifest_digest`.
5. `other_storage` — The listing does not identify this [Bucket](#match-the-storage) or [Filesystem](importInventory-prefix.md#place-the-filesystem-folder).
6. `scoped` — The listing identifies this storage but describes a part other than [one recordable folder or key prefix](importInventory-prefix.md#a-listing-of-one-prefix-imported). When a listing of part of a Filesystem is refused only because it was not kept to one filesystem, so that a listing of the same part kept to one filesystem would pass this check, the details also carry `cause` `not_one_filesystem`.
7. `ends_in_future` — The manifest says the listing began or ended more than 5 minutes after the time on the server's clock. The check compares the times truncated to the microsecond ([Times](wire-rules.md#times)).

At the storage identity check, a Filesystem listing must show that its root is the Filesystem's `path` or a folder placed inside this Filesystem.
A root that cannot be shown to be one of the two is `other_storage` too.

For a part of this storage, the scope check refuses two scope forms at once, a key prefix without a final `/`, or a part with an empty prefix.
It also refuses a prefix the listing's own source contradicts or a prefix naming a folder that cannot be placed.
The server imports one recordable folder or key prefix as what it is.

## What the server reads

The server reads the manifest and checks every file it names against the manifest and the listing's schema, and the columns of the files against each other.
It checks that each part the manifest names begins and ends with the keys the manifest gives that part, which route a read of a key to the part that holds it.
For a part that is a range of a file's rows, it also checks the rows just outside the range.
For a listing in a folder it also checks the first key of each group of rows in each file.
For a listing in an object store it checks several parts at once, which share the memory the import keeps for key indexes.
For each part it reads the end of its file, then the key indexes and key pages that lead to the part's first and last keys, and, for a part that is a range of a file's rows, also the first key page of each group of rows.

It then reads every row once to sum the figures, except for a listing of a whole Bucket in an object store that no refresh has written into, whose figures come from its manifest ([*What is recorded*](importInventory-record.md#what-is-recorded)).
For that listing, the import does not fully verify the order of the keys inside a part, and it does not read the other rows.
A later read that decodes a key out of order, or a row the lister cannot read, refuses the inventory then.
A read of one key decodes only the rows that can hold it, so in a part whose keys are out of order it can miss that key.

## Report a future time

No listing ended later than now. The 5 minutes allow for a clock that runs ahead where the listing was made.
If the final check finds the beginning or end more than 5 minutes ahead of the server's clock, both truncated to the microsecond, the server refuses the import. It records nothing and never moves the time back to now, so no observation gets a future time.
The `message` gives the time the manifest states, truncated to the microsecond, in the [Times](wire-rules.md#times) format.

| Time beyond the 5 minutes at the final listing check | Example message |
|---|---|
| End, even if the beginning is also beyond the tolerance | `the listing says it ended at 2099-01-01T00:00:00.000000000Z, later than now` |
| Beginning, when the end is within the tolerance | `the listing says it began at 2099-01-01T00:00:00.000000000Z, later than now` |

## Match the storage

For a Bucket, use its provider, the scope in which that provider keeps names unique, and its name ([*Which storage it is* in `addStorage`](addStorage.md)).
A same-name container in another Azure account and a same-name S3 bucket with a different recorded partition or endpoint are other storage.
A listing that leaves even one of the three unknown is `other_storage`, with the S3 name match below as the exception.

## A listing of an S3 bucket

Swath's listings of an S3 bucket record its name and not its AWS partition or endpoint.
The partition or endpoint scopes the name ([*Which storage it is* in `addStorage`](addStorage.md)).

For an S3 Bucket, match an S3 listing with no partition and no endpoint by name when its recorded name equals `settings.bucket`.
Accept that match without the missing scope.
Whoever imports it names the Bucket, and so says which bucket of that name the listing is of. This check cannot tell a bucket of the same name in another partition or at another endpoint from the Bucket's own, so the match is never silent.
The inventory carries `storage_match: name_only`, in this answer and wherever it is returned afterwards.

A listing of another provider's bucket, and a listing of an S3 bucket of another name, is `other_storage` whatever else it records.
A listing of an S3 bucket that does record its partition or its endpoint is held to the whole identity: it is of the Bucket only when that scope is the Bucket's, by the table and the rule for endpoints of [`addStorage`](addStorage.md), and the inventory then has no `storage_match`; with another scope it is `other_storage`.
