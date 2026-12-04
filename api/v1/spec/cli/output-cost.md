# Cost rendering

The CLI renders an `estimated_storage_cost` ([`EstimatedStorageCost`](../api/schemas/EstimatedStorageCost.md)) the same wherever it prints, in a cell under `COST/MO` and in a line.

## Round the amount for display

Write `monthly_usd` in whole US dollars, with `$` before the amount and `,` between thousands, as in `$172` and `$1,204`.
Round once from the six places, halves away from zero, unless the amount is a [lower bound](#recognize-a-lower-bound).
Round a lower bound down so that it never says more than what was priced: `3119.760068` is `≥$3,119`.
The six places may have been rounded up by half a millionth, so a lower bound whose six places end in `.000000` is a dollar less: `1.000000` is `≥$0`.

Apply the [lower-bound wording](#recognize-a-lower-bound) to amounts that are bounds.

| Amount that is not a lower bound | Amount before marks |
|---|---|
| Above zero and under a dollar, including six places all 0 when `billable_bytes` is not 0 | `<$1` |
| Nothing at all, `0.000000` with a `billable_bytes` of 0 | `$0` |
| Null cost or null `monthly_usd` | `—` (nothing could be priced). |

Never print `~` or cents. The header `COST/MO`, the word `a
  month` in a line, and one note identify the estimate.
The exact amount is in `-o json` and `-o tsv`, as the six-place string.

## Recognize a lower bound

A cost is a lower bound when the figures beside it are: coverage is `truncated` without `unread_entries_only`, or a group's `truncated_count` is above 0.
A cost is also a lower bound when its `unpriced_objects` is above 0.
For a group, a `cost_unknown_count` above 0 also gives a lower bound.
In those last two cases, some files have no price and are not in the amount.

Never print a lower-bound amount bare. Write `≥$172` in a cell and `at least $172` in a line.
For a lower-bound amount under a dollar, write `≥$0` in a cell and `at least $0` in a line.
When a table cell has a lower-bound amount, explain `≥` once: `note: ≥ covers only the priced
  part at the rates used.`

Show what has no price beside the cost. The `UNPRICED` column of `wide` gives the count and size, as in `12 files, 3.5 MiB`.
Leave the cell empty when there is none. Use `12 files, —` when their size is not known.
Each command entry says how to report what has no price by a note or in the line.

## Mark an assumed price

A cost whose `price_basis` is `assumed` is no statement of what its Bucket's provider charges, and never prints bare.
Its mark is `*`, which means that and nothing else.
Part or all of the amount uses a fallback price list or a tariff based on a setting Varve does not know ([`StoragePricing`](../api/schemas/StoragePricing.md)).
In a cell, put the `*` after the amount, last in the right-aligned cell: `$172*`, `≥$172*`, `<$1*`, `$0*`.
A `—` has none: it is no amount.
The mark is in the cell, on standard output, so a table kept in a file keeps it.

When a table, or the view `du` draws, has such a cell, explain the mark once for the command.
With `table` and `wide`, print the note on standard error after the estimate note.
The command chooses between two forms, never the data.
For the costs of one Bucket (`du`), use the words of the Bucket's price list (`pricing.service`).
For an endpoint the server does not recognize (`aws-s3`), print `note: * estimated at
  Amazon S3 us-east-1 list prices; this endpoint's real prices may
  differ`.
For an endpoint of Tigris (`tigris`), print `note: * estimated at Tigris Global / Single-Region list prices
  (placement assumed); this Bucket's actual placement may cost more`.

For grouped totals (`find
  --group-by`), an assumed amount may include several Buckets.
When the table has an assumed-price mark, print `note: * includes amounts estimated using a
  fallback price list or an assumed tariff; actual prices may
  differ`, also when every marked row is wholly of one Bucket.
No command reads `storages` to choose.

In a line, say the same in words as each entry directs.
[`show`](commands/show.md#the-cost-line) ends its `Cost:` line with the sentence of the one-Bucket form, with its capital after `. `.
[`storage show`](commands/storage-show.md#the-cost-estimate-line) prints it after a label, without `estimated`, from the storage's own `pricing` ([`Storage`](../../openapi/components/schemas/Storage.yaml)).
`tsv` and JSON have no mark and no such note: they have `price_basis`.

## Name the provider list for Cloudflare R2 or Backblaze B2

A Bucket at an endpoint of Cloudflare R2 or Backblaze B2 uses its provider's list (`pricing.service` is `cloudflare-r2` or `backblaze-b2`).
Its `price_basis` is `provider`, and its amounts have no `*`.
The same three places name the list, in the same forms without the mark.

When its table or view has an amount, `du` prints the corresponding note in the place the note of `*` has.
For Cloudflare R2, print `note: Estimated at
  Cloudflare R2 list prices`.
For Backblaze B2, print `note: Estimated at Backblaze B2
  pay-as-you-go list prices`.
`show` ends its `Cost:` line with that sentence.
`storage show` has it after its label, from `at`.
`find --group-by` has no such note.

## Mark Intelligent-Tiering priced at Frequent Access

The listing gives the class alone, and a colder tier costs less.
For `INTELLIGENT_TIERING` priced at Frequent Access, the cost has the mark `†` when at least one of those objects is surely 128 KiB or more.
Such an object could move to a colder tier.
The answer gives the class's objects and bytes, not each object's size.
It is sure only where the priced objects average 128 KiB or more.
Objects that average less have no mark, even where one of them could move.

In a cell the `†` is after the amount and before a `*`: `$23†`, `≥$23†*`.
Only a row whose classes the answer gives can have it.
In the table and the view, that means a row of `du --by class` or the first row of `du`, TARGET's.
No other row of `du` and no group of `find --group-by` can have the mark.
When a cell has it, print one note after the estimate note and before the note of `*`: `note: † Intelligent-Tiering uses Frequent Access. A colder
  tier costs less.`
`show` says it in a line of its `Cost:`, without the mark.
`tsv` and JSON have no mark and no such note.

## Include the cost column

With `table` and `wide`, print `COST/MO` only when at least one row has an amount.
Otherwise leave out both header and cells.
Right-align the cells of `COST/MO` in every table that has the column.
`tsv` always includes `monthly_usd` and, after the other cost columns, `price_basis` (`provider` or `assumed`).
Each is `\N` where there is no amount.

## Print cost notes in order

With `table` and `wide`, print each applicable note once for a command on standard error, whether or not standard output or standard error is a terminal.
With `tsv` and JSON none is printed.
When the cost column prints, give the notes in this order.

1. Print the estimate note on one line. For one price-table day, use `note: Estimated at DATE list prices, in USD; bills and savings
  may differ.`
   DATE is `pricing.rates_as_of`, the day the price table was fetched, which is not the time of the inventory.
   Where rows are priced from tables of several days, use `note: Estimated at
  list prices (oldest DATE), in USD; bills and savings may differ.` with the oldest of their days.
2. Print the notes of the marks the cells have, `†` before `*`. The [Cloudflare R2 or Backblaze B2 note](#name-the-provider-list-for-cloudflare-r2-or-backblaze-b2) takes the assumed-price note's place under its own rule.
3. Where an Azure table (`pricing.service` `azure-blob`) priced a row, print `note: Azure rates assume a flat namespace.` subject to the grouped pricing rule below.
4. If a cell has a lower-bound amount, print the note of `≥`.
5. Last, in `du`, where TARGET's `classes` have `INTELLIGENT_TIERING` with an amount, whether or not a cell has `†`: `note: this Bucket holds N objects (SIZE) in S3
  Intelligent-Tiering, priced here at the Frequent Access rate, the
  highest tier; an amount that includes them, and what deleting them
  saves, can be lower.`, N and SIZE being that class's `subtree` count and size, with `≥` before each when the coverage is `truncated` without `unread_entries_only`, and `1 object` for one.

The [`cost` help topic](../../../../docs/reference/topics/cost.md) covers the volume tier and what deleting saves.

## Apply the grouped pricing rules

`find --group-by` prints the same class note for each Bucket of its groups priced from Amazon S3's table (`pricing.service` `aws-s3`).
Read each such Bucket's root once with `getUsage` at depth 0.
Print the class note when the root report gives the Intelligent-Tiering class an amount, whether or not a cell has the tier mark.
Print the qualifying notes in order of storage ID, after the notes of the rows.
Prefix each with the Bucket's slug and `: `.
If the CLI cannot read such a Bucket's usage report, print a warning instead.

`find --group-by` has `pricing` for each storage of a key, not for each value.
For DATE, take the oldest of the tables of the keys that have a row with an amount.
Where such a key has values not shown, that may be older than the tables of its rows.
When such a key has values not shown, print the Azure note only where Azure's is the key's one table.
