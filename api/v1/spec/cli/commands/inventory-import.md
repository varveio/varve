# varve inventory import: rules

What LOCATION is decides what becomes of the listing.

| LOCATION | What the server has afterwards |
|---|---|
| A folder on this machine | A copy, which the command [sends it](../sending-a-listing.md). The folder is not needed any more. |
| An address in an object store | The address. The server reads the listing there each time, so it has to stay. |

The command changes and deletes nothing at LOCATION.

- A listing of one folder of a Filesystem, or of one key prefix of a Bucket, is
  imported as what it is (`commitInventory`, [*A listing of one prefix, imported*](../../api/commitInventory-prefix.md#a-listing-of-one-prefix-imported)):
  see the [`, of ` suffix](#the-inventory-line) in
  `inv_d6jg3b8fctc5g3p2m7m0 completed (1,204 files, 48.6 GiB on disk), of work:lab`
  and the [`Prefix:` detail](#the-inventory-details), in this version as in any. A listing of the whole storage that is in use stays in use beside it ([the note on it](#the-note-on-the-listing-kept-in-use)), until `varve inventory use ID`. Once it is in use, `ls`, `du` and the browser read it: inside its folder or key prefix the figures of the listing, above it lower bounds or unknowns, and outside it the failure `INVENTORY_NOT_USABLE` with the reason `outside_prefix` (`errors`), never an empty table or a 0

- Any storage can be imported into, whoever reads it.

- A LOCATION that begins with a scheme and whose query has a signature parameter is refused first, exit 2, and
  no operation is called ([signature checks](../targets-uris.md#refuse-a-signature-in-a-typed-address)).

## The listing location

A listing is imported from a folder or a key prefix, whatever the storage is: where a listing is kept says nothing of what it lists.
Check the [signature](../targets-uris.md#refuse-a-signature-in-a-typed-address) and then the [scheme](../targets-uris.md#recognize-a-scheme).

| LOCATION | What the command does |
|---|---|
| Begins with `s3://`, `gs://` or `az://` (`az://ACCOUNT/CONTAINER/PREFIX`) | Calls `commitInventory` with the word as typed as `location`. It reads nothing itself. The server reads the listing in place, with its own credentials, when [it may read there](../../api/commitInventory.md#what-a-client-may-name). |
| Anything else | Takes a folder on the machine where the command runs, made absolute against the working directory. It reads `manifest.json` there and the parts it names, and [sends them](../sending-a-listing.md). It sends the absolute path as `imported_from`. |

With no endpoint, the server is the command's own process, and may read any address. It takes a folder through a drop-off of its own, as any server does.
A listing in a folder of another machine is imported by running the command there.

## The expected digest

`--expected-digest DIGEST` is the digest the listing's manifest must have.
For an address in an object store, the command sends it as `manifest_digest`, and the server compares.
For a folder, the command compares it itself, before it reserves a drop-off. It then sends the digest of the manifest it read.
Another digest is `INVALID_INVENTORY` with the reason `digest_mismatch`, exit 1. For a folder the sentence is `the manifest at LOCATION has the digest FOUND, not DIGEST`.
Without the flag, any manifest is taken.

## Refusals

Each gives exit 1, and puts nothing in use. The command makes the first three before it calls the server. One that the server gives after it has read the listing leaves a `failed` inventory.
A report given with `--format` that the command cannot convert is refused with `failed to convert FORMAT report: ` and the cause. The cause names no credentials file, no user of an address and no query of one.
A conversion that ended with a listing known to lack entries, as with `--option partial=true`, is no refusal: the listing is sent and recorded, and [not put in use](../../api/commitInventory.md#its-use).
An answer `UNAVAILABLE` or `INTERNAL` to the commit [does not tell whether the listing was recorded](../sending-a-listing.md#when-the-listing-may-have-been-recorded).

| Refusal | Code and reason | Sentence |
|---|---|---|
| A LOCATION that is a link, is reached through a link, or is no folder | `INVALID_INVENTORY`, `location_unreadable` | `LOCATION cannot be read: not a folder, or a link to one` |
| Any other folder that cannot be read | `INVALID_INVENTORY`, `location_unreadable` | `LOCATION cannot be read: ` and the reason |
| A folder that holds no `manifest.json` with its parts | `INVALID_INVENTORY`, `not_a_listing` | `LOCATION holds no listing: ` and what was found |
| An address the server may not read | `INVALID_REQUEST`, `location_not_allowed` | `this server does not read listings at LOCATION` |
| An address inside a Bucket whose reader is `client` | `INVALID_REQUEST`, `client_reader` | `LOCATION is in SLUG, which only the client reads` |
| An address whose store [does not answer](../../api/commitInventory.md#a-store-that-does-not-answer) | `UNAVAILABLE` | the server's message. Nothing is recorded when it is the manifest that could not be read. |
| Any other, for a folder | | [Sending a listing to the server](../sending-a-listing.md#refusals) |
| Any other, for an address | The refusal of [`commitInventory`](../../api/commitInventory.md#the-order-of-the-checks), or the [`error` of an inventory that failed](../../api/commitInventory.md#check-the-listing) | the server's message |

It follows no link on the way to the folder, as [`storage add`](storage-add.md) follows none. Give the path that has no link in it.
For `location_not_allowed`, print these steps in order. For `client_reader`, print the second alone.

1. `to let it read there: start the server with varve serve --allow-import-from LOCATION`.
2. `to import a copy: download the listing and give its folder`.

For `location_unreadable` of an address, print the step `to let the server read it: give the server's account read access to LOCATION`.

An inventory recorded but not put in use also gives exit 1, when the command was asked to put it in use and `use_error` is not null.
A repeat of an import of the same address, with the same manifest there, prints the inventory recorded then, and changes nothing: `varve inventory use ID` puts it in use.
A repeat of an import of a folder records a second inventory.

## The inventory line

For non-null `scope_prefix`, append `, of ` and the folder or key prefix as a TARGET.
For example: `inv_d6jg3b8fctc5g3p2m7m0 completed (1204 files, 48.6 GiB on disk), in use, of work:lab`.

When import was asked to put the inventory in use but did not, check `use_error`.
If it is non-null, print the error `ID was not put in use: ` followed by `use_error.message` after the details.

## The inventory details

Under the receipt, print only the following [`inventory show` lines](inventory-show.md), in this order:

1. Print `ID:` and `Storage:`. For a listing of one prefix, print `Prefix:` next.
2. Print `Origin:`, `Files kept:`, `Imported from:`, `Refreshable:`, `Status:`, `In use:`, `Location:` and `Created:`.
3. Print `Ended:` when `finished_at` is present.
4. For a `completed` listing, print `Coverage:`, `Files:`, for a Filesystem `On disk:`, then `Size:` and `Listed:`, or for a store's report `Report:` and `Current through:`.

## The note on the listing kept in use

An import of one prefix, or of a listing older than the one in use, can leave the whole-storage listing in use ([*Its use*](../../api/commitInventory.md#its-use)).
If `--no-use` was not given, `in_use` is false and `use_error` is null, exit 0 and print the note and step in order:

1. For a listing of one prefix, `ID was not put in use: SLUG has a listing of the whole storage in use`. For any other, `ID was not put in use: SLUG has a newer listing in use`.
2. `to browse it: varve inventory use ID`, using the imported inventory's ID.

With `-o json`, omit both.
A [repeat of an import of the same address](#refusals) puts nothing in use. With `--no-use` or without, its note is `ID is already imported and in use; nothing changed`, or `ID is already imported but not in use; nothing changed` with step 2; when the inventory in use is [current through](../../api/schemas/InventoryResult.md#current_through) a later time than the one imported again, `: SLUG has a newer listing in use` follows `not in use`.
A repeat of an import that was refused before still has its `use_error`: print that error, with exit 1, in place of the note.

## The Bucket name match note

When `storage_match` is `name_only`, print this note on a first import and on a repeat:

`this listing does not record which S3 partition or endpoint it was made against; it was matched to BUCKET by name`

Use the slug of the Bucket named by `storage_id`. For example:

`note: this listing does not record which S3 partition or endpoint it was made against; it was matched to archive by name`

Write one line on standard error after the inventory line and before any error putting it in use.
With `-o json`, omit the note. The answer includes `storage_match`.
