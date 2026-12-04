# varve inventory resume: rules

- When the command sends a Bucket's credentials to an endpoint whose scheme is `http`, it prints the note `storage add` prints for that Bucket, in the same words and with the same step (`storage add`), on standard error: once for the endpoint in a run of varve, and whether or not the command failed. It sends them when the operation carried on a listing of the Bucket, with --no-wait as without. It is never printed when the Bucket is asked nothing: not when the operation refuses the command and nothing is carried on, as `INVENTORY_NOT_RESUMABLE` does. Nor is it printed for a listing made without credentials (the inventory's `anonymous` is true), nor with `-o json`

- A change to the Bucket's `anonymous` does not change a listing already begun: the resume lists in the mode the inventory's `anonymous` records, and the change applies to the next new inventory

## The TSV row

Use the row of `inventory list` selected as for [inventory create](inventory-create.md#the-tsv-row), including its --no-wait case.

## The resume receipt

Print `Resumed ID` on success. Every successful answer has `changed` true.
The operation refuses an inventory that is not interrupted with `INVENTORY_NOT_RESUMABLE`. It never returns that inventory unchanged.
