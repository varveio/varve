# varve show: rules

- A TARGET that is not registered is the failure `PATH_NOT_REGISTERED`, exit 1, with nothing on standard output. Where a registered path is above it, `show` prints under the error's steps, on standard error, the tags the path inherits, each with the path it is set on (`errors`, `PATH_NOT_REGISTERED`)
- An automatic registration is a TARGET that is not registered: `getPath` answers it so unless `--include-automatic` sends `include_automatic`. Where `getPath` with `include_automatic` answers it, `show` prints first among those steps `an inventory count keeps figures for this folder`, and the step `to show them: varve show --include-automatic TARGET`.

## The Path measured line

Use the [fixed words for the age of a measurement](../output-terminal.md#age-of-figures).
The lines through `Modified:` describe this one read.

| Path observation | Value after the label |
|---|---|
| `observation.source` is `live` | The measurement time followed by `, live`. |
| The source is `inventory` | The measurement time followed by `, inventory ID`. |
| `observation` is null | Print `never` alone. Omit all subsequent lines except `Cost:`, which comes from a separate read. |

The measurement time is `observation.observed_at`.

## The Cost line

For human-readable output on a Bucket with an inventory in use, read `estimated_storage_cost` from [the `getUsage` cost read](../one-command-one-operation.md#the-cost-of-a-path-in-a-bucket).
That read selects the object or key prefix to price.
The inventory and the path observation above the cost can describe different reads.

Apply the first matching row before formatting a priced amount.

| Input or inventory result | What to print |
|---|---|
| `-o json` | Return the answer from `getPath` without a cost. Use `varve du TARGET -d 0 -o json` for cost. |
| Filesystem path or Bucket with no inventory in use | Omit the line. |
| The inventory in use covers one imported prefix and `getUsage` refuses the path with reason `outside_prefix` | Omit the line. |
| The inventory's `kind` is null and a stored observation other than `absent` is newer than the inventory's `observed_at` | Print `Cost:  not known: the inventory as of TIME lists nothing here, and the path was measured after it`. TIME is the inventory's `observed_at` as a time. Never print `$0` here. |
| The inventory's `kind` is null, `observation` is null, and `registered_at` is after the inventory's `observed_at`, as for a path registered or relinked after the listing | Print `Cost:  not known: the inventory as of TIME lists nothing here, and the path was registered after it; run varve refresh TARGET`, with the [step that measures the path](find.md#the-step-that-measures-a-path), an unlisted path's, after `run`, and without `; run` and a command where there is none, as on a read-only server. Never print `$0` here: `find --group-by` has no figure for it either. |
| Nothing could be priced and `monthly_usd` is null | Omit the line. |

For a priced object or prefix, `show` uses the same words on the line and below it. Assemble the line in this order.

1. Format the amount under the [cost rounding rules](../output-cost.md#round-the-amount-for-display). Prefix it with `at least` under the [lower-bound rule](../output-cost.md#recognize-a-lower-bound).
2. Append ` a month, storage only. Inventory as of ` and the usage answer's `observed_at` as a [time](../output-terminal.md#alignment-counts-and-times).
3. When `unpriced_objects` is positive, append `; N file(s), SIZE have no price`. N counts those files. Format `unpriced_bytes` as a size for SIZE.
4. When a price-list sentence applies below, append `. ` and that sentence.

For example, `Cost:  $172 a month, storage only. Inventory as of 2026-11-24 03:10 UTC`.

| Price basis and service for the priced Bucket | Last sentence on the Cost line |
|---|---|
| `price_basis` is `assumed`, unrecognized endpoint using the Amazon S3 list | `Estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ` |
| Assumed basis, Tigris endpoint | `Estimated at Tigris Global / Single-Region list prices (placement assumed); this Bucket's actual placement may cost more` |
| `pricing.service` is `cloudflare-r2` | `Estimated at Cloudflare R2 list prices` |
| Service is `backblaze-b2` | `Estimated at Backblaze B2 pay-as-you-go list prices` |
| Any other priced Bucket | End after the inventory time or unpriced files. |

The [one-Bucket price-list rules](../output-cost.md#mark-an-assumed-price) govern these forms.
For an unrecognized endpoint, the complete line can read `Cost:  $172 a month, storage only. Inventory as of 2026-11-24 03:10 UTC. Estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ`.

Under a priced line, align each applicable sentence with the amount. Print them in this order.

1. When the answer has `pricing`, print `Estimated at DATE list prices, in USD; bills and savings may differ.` Use `pricing.rates_as_of` for DATE. Otherwise print `Deleting these objects may save less.`
2. When the answer's `classes` would qualify for the [`†` mark](../output-cost.md#mark-intelligent-tiering-priced-at-frequent-access), print `Intelligent-Tiering uses Frequent Access. A colder tier costs less.`
3. When `pricing.service` is `azure-blob`, print `Azure rates assume a flat namespace.`

## The Tags line

Print one line per member of `effective_tags`, in key order, using the [`key=value` format](../output-human.md#text-for-people).
Label the first line and indent the others beneath it.
After an inherited tag, print spaces and `(from slug:path)` naming the path where it was set.

## The Coverage line

Print `full` or `truncated` for a measured path. Omit this line for `absent`.

## The Files line

Omit the line when `subtree` is null. Otherwise print `subtree.file_count`.
Use the [lower-bound form `at least N`](../output-human.md#lower-bounds) for `truncated` coverage without [`unread_entries_only`](../output-coverage.md#unread-entries).

## The On disk line

Omit this line for a Bucket, which has no allocation figure.
For a Filesystem, read `allocated_bytes` from the entry for a file and from the subtree otherwise.
Format a known value like Size, including [`at least …` for truncated coverage without `unread_entries_only`](../output-human.md#lower-bounds).
For a null value, use the [unknown-size form `—` without `at least`](../output-coverage.md#unknown-and-incomplete-sizes).

## The Size line

Read `size_bytes` from the entry for a file or object and from the subtree otherwise.
For a known size, apply the [`at least …` rule for truncated coverage without `unread_entries_only`](../output-human.md#lower-bounds).
When the listing records no length for any file the refresh found, `size_bytes` is null.
[Print a null size as `—` without `at least`, whatever the coverage](../output-coverage.md#unknown-and-incomplete-sizes).

## The Modified line

Use `last_modified_at` from the same `entry` or `subtree` as [Size](#the-size-line).
Omit a null time.
For truncated coverage without `unread_entries_only`, prefix the [formatted time](../output-terminal.md#alignment-counts-and-times) with `at least`.
For example, `Modified:  at least 2026-11-20 09:12 UTC` reports the newest change the read saw. An entry it missed may be newer.

## The Exclusions line

Read `observation.exclusions`. Print the nonzero counts as `reason=count` in this order: permission_denied, symlink, over_budget, io_error.
Omit the line when all four are zero.
Report a positive nested_mount count in the [other-disks note](../output-coverage.md#other-disks).

## The TSV row

Use the returned path for the `registered` columns of `paths --nearest` with `-o tsv`. Apply the [single-item TSV rule](../output-columns.md#one-item-in-tsv).

## The Type as line

Print this line only for a path that has a [form to type](../output-names.md#show-the-form-beside-the-displayed-path).
