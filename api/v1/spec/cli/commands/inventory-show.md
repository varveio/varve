# varve inventory show: rules

- An inventory whose `storage_match` is `name_only` gets, after its lines, the note `inventory import` prints for it, in the same words (`inventory import`): `note: this listing does not record which S3 partition or endpoint it was made against; it was matched to BUCKET by name`, BUCKET being the slug of `storage_id`, as the line `Storage:` has it. It is on standard error, with `--wait` as without it. With `-o json` it is not printed: `storage_match` is in the answer

## The Prefix line

For a listing of one prefix, print the folder or key prefix as a TARGET, such as `work:atlas/runs`.
For a whole-storage listing, `scope_prefix` is null. Apply [the rule for a null line](../output-human.md#text-for-people).

## The Imported from line

Show `imported_from` as text. Apply [the rule for a null line](../output-human.md#text-for-people).

## The Stop requested line

Show `cancel_requested_at` under [the rule for a null line](../output-human.md#text-for-people).

## The Progress line

Print `progress.entry_count` followed by ` entries, ` and a size.
For a Bucket, use `progress.size_bytes`.
For a Filesystem, use `progress.allocated_bytes` with [the disk suffix ` on disk` or the unknown figure `— on disk`](../output-human.md#read-a-byte-figure).

## The Files line

For `result.file_count`, use [the inventory analysis form `at least N`](../output-human.md#lower-bounds) when truncated, subject to [the exception for `result.unread_entries_only`](../output-coverage.md#unread-entries).

## The On disk line

Format `result.allocated_bytes` like [Size](#the-size-line), including [the dash `—` for an unknown figure](../output-coverage.md#unknown-and-incomplete-sizes). Omit the line for a Bucket.

## The Size line

Format `result.size_bytes` as a size. Apply [the rule that puts `at least` before the file count alone](../output-human.md#lower-bounds).
Whatever the coverage, Size has no `at least`.
When the listing records no length for any file it lists, the size is null. It is null too for a listing of a whole Bucket kept in place in an object store whose lengths are not summed yet, until an inventory analysis sums them. Use [the unknown size `—`](../output-coverage.md#unknown-and-incomplete-sizes).
Where `result.unsized_files` is null, print no [note of files with no recorded length](../output-coverage.md#report-what-a-printed-size-leaves-out).

## The Listed line

Print `result.listing_started_at`, then ` to `, then `result.listing_finished_at`. Omit the line for a [report](#the-report-and-current-through-lines).

## The Report and Current through lines

For an inventory converted from a store's own report, print `result.report.format`, then ` from `, then `result.report.reported_at`, as in `Report: s3-inventory from 2026-11-24 00:00 UTC`.
Then print `result.current_through` on the `Current through:` line. Otherwise omit both lines.

## The Artifact line

Print `result.artifact_state` when the result includes the member. Otherwise omit the line.

## The Interrupted because line

Print `interruption_reason` when the answer includes the member. Otherwise omit the line.

## The Resume line

Print `resume_reason` when the answer includes the member. Otherwise omit the line.

## The Stored line

Print `stored_bytes` as a size when the answer includes the member. Otherwise omit the line.
