# varve register: rules

- With `-f`, a new path can get no first measurement. To measure such paths
  together, refresh a registered path above them.

- When the command sends a Bucket's credentials to an endpoint whose scheme is `http`, it prints the note `storage add` prints for that Bucket, in the same words and with the same step (`storage add`), on standard error: once for the endpoint in a run of varve, and whether or not the command failed. It sends them for the first reading of a path it registers, when that reading was a live read made or tried: the answer's `refresh.source` is `live`, or `refresh.outcome` is `failed`. It is never printed when the Bucket is asked nothing: not when no reading was taken (`refresh.outcome` is `skipped`, as with --no-refresh, for a path registered already, and for a Bucket whose live listing is off), and not when the reading was of the inventory in use (`refresh.source` is `inventory`). With -f it is printed, after the result of the batch, for the items whose `refresh` is true and whose reading was such a live read (`result.refresh` of the item says so, as `refresh` of the one answer does), once for the endpoint, and for no other item: `varve register work: -f paths.json`, whose file has `{"path": "atlas", "refresh": true}` for a Bucket `work` at `http://minio.lab.example:9000`, ends with the note and its step `endpoint: http://minio.lab.example:9000`. Nor is it printed with `-o json`

- When the command is interrupted after it sent the registration, without `-f`, it reads the path (`getPath`): `registerPath` commits the registration before the first reading it waits for, so the interrupt may come after the write. Where the path is then a manual registration, the failure is `canceled; TARGET is registered`, with the step `to see it: varve show TARGET`, and exit 130; otherwise it is the cancellation as for any command.

## The TSV rows

Without -f, use the `registered` columns of `paths --nearest` with `-o tsv`. Read the path from the returned `registration`.
With -f, print one header, then one row per item with a `result.registration`, in answer order.
Apply [the TSV header rule for `--no-header`](../output-columns.md#tsv).

## The batch file

FILE is one JSON object whose only member is `items`, the `items` of `PathBatchRequest`.
The CLI rejects any other member before it calls the operation. Only the flags can set `dry_run` and `atomic`.
The operation checks what each item holds. See [the CLI file checks](../errors.md#apply-the-file-checks-in-order).

Build the body's `items` by joining each `path` to the target's path.

| Storage | Join |
|---|---|
| Filesystem | Join with `/`. |
| Bucket | Join to the letter. |

## The Registered line

For a newly registered path, when `refresh.outcome` is `succeeded`, append the suffix for the path.

| Path in the successful reading | Suffix |
|---|---|
| Folder or prefix | ` (N files, SIZE)` |
| File or object | ` (SIZE)` |
| Nothing there | ` (absent)` |

For truncated coverage without `unread_entries_only`, apply the [write receipt’s lower-bound rule](../output-human.md#lower-bounds) to print `at least N files`.
For a Filesystem, use [space on disk](../output-human.md#read-a-byte-figure), including the ` on disk` suffix, as in `(3 files, 12.0 KiB on disk)`.

## The reading source

Use the observation's source to finish the receipt.

| Observation | Before the closing parenthesis |
|---|---|
| Its `source` is `inventory` | Use `inventory_id` and `observed_at` for the [inventory suffix and listing end time](../output-terminal.md#age-of-figures). |
| Its `source` is `live` | Append nothing. |

For one object the receipt can read `Registered messy:loose (6 B, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)`.
Folder examples include `(1,204 files, 48.6 GiB, from inventory …)` and `(at least 18 files, 4.9 KiB, from inventory …)`.

[The first observation](../../api/registerPath.md) uses an inventory only when it lists something at the path (see [`Storage.live_listing`](../../api/schemas/Storage.md#live_listing)).
Register never takes `absent` from an inventory. Here `(absent)` always comes from a live read and has no addition.
[`refresh` can report an inventory absence](refresh.md#the-refreshed-line).

With `-o json`, the operation's answer gives the same facts in `observation.source`, `inventory_id` and `observed_at`.

## The registration details

Use the `registration` the operation returned, without reading again.
Follow the order and rules of [`show`](show.md) for its `Path:`, `Registered:`, `Tags:` and observation lines.
Omit `Cost:`, which requires a separate read that a write does not make.

For example, `varve register work:atlas --tag stage=raw` prints `Registered work:atlas (3 files, 12.0 KiB on disk)`.
The `show` lines below begin with `Path: work:atlas`, `Registered:` and its time, `Tags: stage=raw`, then `Path measured:` and the observation details.

## The first reading warning

When `refresh.outcome` is `failed`, print the warning `the first reading of slug:path failed: ` followed by `refresh.error.message`.
Use the server’s message as written. For `STORAGE_UNREACHABLE` with reason `region_redirect`, add the [region repair step](../errors-storage.md#the-unreachable-storage-sentence).
For every other first-reading warning, print no step.

For example, the five-second limit can expire before the reading finds anything there.
If the reading gave the path no observation and returned `INCOMPLETE_COVERAGE`, print neither the sentence nor the step for a failed refresh.

## The missing path note

Without -f, this note applies when `created` is true and the caller typed TARGET as a path on this machine with nothing there now.
After the other lines, print `nothing is at that path now` on standard error.
The path is registered and the exit code stays 0.
Both `edit` and `tag` print the note when they register such a path.

A Bucket path typed without its final slash has [its own note](../targets-forms.md#a-bucket-path-without-its-final-slash) when the command registers the key without having found it.

## The batch receipt

With -f, print one line per item. Write its `status`, one space and the path as a TARGET.
For `invalid` and `failed`, append `: ` and the error sentence.
The line prints the path without [what a message hides](../errors.md#what-a-message-hides). With `-o json`, so does the `path` of an item that is `invalid`, `failed` or `skipped`, and so does its `error` where it repeats that path; any other item has its path exactly, as the record does.

With --dry-run, use the same lines. The values `created`, `updated` and `unchanged` of `PathBatchItemResult.status` say what would happen without --dry-run. Nothing was written.
