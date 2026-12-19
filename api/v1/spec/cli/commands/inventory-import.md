# varve inventory import: rules

- A listing of one folder of a Filesystem, or of one key prefix of a Bucket, is
  imported as what it is (`importInventory`, [*A listing of one prefix, imported*](../../api/importInventory-prefix.md#a-listing-of-one-prefix-imported)):
  see the [`, of ` suffix](#the-inventory-line) in
  `inv_d6jg3b8fctc5g3p2m7m0 completed (1,204 files, 48.6 GiB on disk), of work:lab`
  and the [`Prefix:` detail](#the-inventory-details), in this version as in any. Without `--no-use`, such a listing is put in use only when the storage has no listing of the whole storage in use; when it has one, the listing is recorded, the listing of the whole storage stays in use, the CLI prints [the note and step `to browse it: varve inventory use ID`](#the-whole-storage-listing-note), and the exit code is 0; that import tries nothing, so on a repeat of an import that was once tried and refused the inventory still has its `use_error`, and the error is printed with exit 1 in place of the note. `varve inventory use ID` puts it in use in either case, and `varve inventory use` of the listing of the whole storage switches back. Once it is in use, `ls`, `du` and the browser read it: inside its folder or key prefix the figures of the listing, above it lower bounds or unknowns, and outside it the failure `INVENTORY_NOT_USABLE` with the reason `outside_prefix` (`errors`), never an empty table or a 0

- A listing is imported from a path, or from an `s3://`, `gs://` or `az://`
  prefix (`az://ACCOUNT/CONTAINER/PREFIX`), whatever the storage is: where a
  listing is kept says nothing of what it lists. A LOCATION that begins with a
  scheme and whose query has a signature parameter is refused first, exit 2, and
  no operation is called ([signature checks](../targets-uris.md#refuse-a-signature-in-a-typed-address)). After
  the command-line address checks, it sends the word, and the operation reads it
  with the credentials found on the server's machine, which for an `az://`
  address are Entra ID alone (`importInventory`).

## The inventory line

For non-null `scope_prefix`, append `, of ` and the folder or key prefix as a TARGET.
For example: `inv_d6jg3b8fctc5g3p2m7m0 completed (1204 files, 48.6 GiB on disk), in use, of work:lab`.

When import was asked to put the inventory in use but did not, check `use_error`.
If it is non-null, print the error `ID was not put in use: ` followed by `use_error.message` after the details.

## The inventory details

Under the receipt, print only the following [`inventory show` lines](inventory-show.md), in this order:

1. Print `ID:` and `Storage:`. For a listing of one prefix, print `Prefix:` next.
2. Print `Ownership:`, `Status:`, `In use:`, `Location:` and `Created:`.
3. Print `Ended:` when `finished_at` is present.
4. For a `completed` listing, print `Coverage:`, `Files:`, for a Filesystem `On disk:`, then `Size:` and `Listed:`.

## The whole-storage listing note

When a one-prefix import leaves the whole-storage listing in use, check the request and response.
If `--no-use` was not given, `in_use` is false and `use_error` is null, print the note and step in order:

1. `ID was not put in use: SLUG has a listing of the whole storage in use`
2. `to browse it: varve inventory use ID`, using the imported inventory's ID.

With `-o json`, omit both.

## The Bucket name match note

When `storage_match` is `name_only`, print this note on a first import and on a repeat:

`this listing does not record which S3 partition or endpoint it was made against; it was matched to BUCKET by name`

Use the slug of the Bucket named by `storage_id`. For example:

`note: this listing does not record which S3 partition or endpoint it was made against; it was matched to archive by name`

Write one line on standard error after the inventory line and before any error putting it in use.
With `-o json`, omit the note. The answer includes `storage_match`.

## The listing location

After the [signature](../targets-uris.md#refuse-a-signature-in-a-typed-address) and [scheme](../targets-uris.md#recognize-a-scheme) checks, set location from the operand.
If it begins with `s3://`, `gs://` or `az://`, send it exactly as typed.
Otherwise treat it as a path on the server's machine and make it absolute against the working directory.
