# Break down a bucket's cost

Rank prefixes by estimated monthly cost and see which storage classes
contribute to one prefix's estimate.

## Before you begin

With live listing on and no inventory in use, plain `du` gives a one-off size check on a [supported Bucket](see-sizes.md#buckets-you-can-read-live).
Live reads also show estimated costs. Each live read sends LIST requests that the provider may charge to the Bucket owner.

For the cost and storage-class breakdown below, use a saved listing covering your prefix.
It also gives you fast repeat and offline reads. Have `jq` ready for the JSON check.

Skip the example setup if you already listed `1000genomes`.

Varve saves object keys and sizes. The Bucket owner pays for LIST requests.
Listing this bucket took 5.1 s on a 16-vCPU Arm VM in the [measured run](../../README.md#try-it-on-a-public-bucket).

See [List a whole storage](list-a-storage.md).

<!-- example: seed=empty bucket=1000genomes -->
```sh
varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
varve inventory create 1000genomes
```

## 1. Rank prefixes by cost

Sort the rows by cost. For the signs beside a partial estimate, see
[Cost estimates](../concepts/cost-estimates.md#the-signs-beside-an-amount).

<!-- example: continue -->
```console
$ varve du 1000genomes: -d 1 --sort cost
Inventory as of 2026-12-03 17:52 UTC · 0s ago
PATH          FILES       SIZE  COST/MO
1000genomes: 477,714  696.8 TiB  $16,411
technical/   118,663  242.1 TiB   $5,701
phase3/      280,114  235.6 TiB   $5,549
…
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

`technical/` leads the prefix rows. The row above it is the Bucket total.
The $16,411 monthly estimate uses the first list-price tier for every byte. Tiered S3 pricing would be lower at this size.

## 2. Split a prefix by storage class

Ask for one row per storage class under `technical/`.

<!-- example: continue -->
```console
$ varve du 1000genomes:technical/ --by class
Inventory as of 2026-12-03 17:52 UTC · 0s ago
CLASS       FILES       SIZE  COST/MO
STANDARD  118,663  242.1 TiB    $5,701
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

`STANDARD` accounts for the entire estimate here. Use `--by class`
without a depth flag. See the [`du` reference](../reference/cli/du.md).

## Check it worked

To get the amount before table rounding, extract `monthly_usd` from the
same prefix's JSON. The amount is a decimal string in US dollars.

<!-- example: continue -->
```console
$ varve du 1000genomes:technical/ -d 0 -o json | jq -r '.estimated_storage_cost.monthly_usd'
5701.232640
```

The sample decimal rounds to the $5,701 you saw above.

In wide owner totals, `UNCOSTED` counts paths with no known cost and
`UNPRICED` shows the files and bytes left out of a priced total. See the
[`find` rules](../../api/v1/spec/cli/commands/find.md).

## Next

- [Browse a folder](browse-a-folder.md)
- [Cost estimates](../concepts/cost-estimates.md)
- [Use output in scripts](use-output-in-scripts.md)
