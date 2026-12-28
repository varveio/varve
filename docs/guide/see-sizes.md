# See sizes by folder

Use `varve du` to see which folders or key prefixes hold the most data.

## Before you begin

On your own disk with live listing on and no inventory in use, give `du` your folder's address.
It walks that folder each time. Use a saved listing for faster repeat reads or when the disk is offline.

### Buckets you can read live

With live listing on and no inventory in use, `du` walks the prefix on a supported Bucket.

- **S3** supports live reads on general-purpose buckets and compatible endpoints. S3 directory buckets support no live reads.
- **Google Cloud Storage** supports live `ls`, `du` and `patterns`.
- **Azure Blob Storage** supports live `du` and `patterns` when the account says whether its namespace is flat or hierarchical (Data Lake Storage Gen2), or with `--azure-assume-flat`. In a hierarchical namespace, each directory counts as an object, usually of zero bytes. A one-level `ls` can work even when a walk cannot.

The provider may charge the Bucket owner for each run's LIST requests.

### The 1000 Genomes example

For a one-time size check, run `varve du s3://1000genomes/phase3/ --anonymous`. Varve lists that prefix without credentials and saves nothing. Use `patterns` for path patterns or `ls` for one level. Live reads also show estimated monthly costs.

To follow the saved-inventory example, add the public Bucket.

<!-- example: seed=empty bucket=1000genomes -->
```sh
varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
varve du 1000genomes:phase3/ -d 1
```

For fast repeat or offline reads, use a saved listing covering your prefix. The next table uses one.
Skip this step if you already listed `1000genomes`.

- Varve saves the object names and sizes. Listing this bucket took 5.1 s on a 16-vCPU Arm VM in the [measured run](../../README.md#try-it-on-a-public-bucket).
- The Bucket owner pays for the LIST requests.
- The new inventory changes the figures other readers see.
- The storage's settings say how many whole-bucket listings Varve keeps.
  Varve deletes older listings it made beyond that limit without asking.
  [List a whole storage](list-a-storage.md).

<!-- example: continue -->
```sh
varve inventory create 1000genomes
```

## 1. Show two levels of sizes

A live disk walk has no fixed time limit. Use `--max-duration` to stop it early. If time runs out, `≥` marks the lower bounds.

Here `du` reads the Bucket's inventory. See [The source of a figure](../concepts/source-of-a-figure.md).

<!-- example: continue -->
```console
$ varve du 1000genomes: -d 2 --sort files
Inventory as of 2026-12-03 17:54 UTC · 0s ago
PATH                         FILES       SIZE  COST/MO
1000genomes:               477,714  696.8 TiB  $16,411
phase3/                    280,114  235.6 TiB   $5,549
phase3/data/               278,931  235.0 TiB   $5,535
phase3/integrated_sv_map/    1,183  588.2 GiB      $14
technical/                 118,663  242.1 TiB   $5,701
…
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

`Inventory as of` dates the listing. The first row totals the target,
including any objects directly under it. Those objects have no child
row in this table, so the child rows can add up to less than the target.

A Bucket's `FILES` counts every object, as the Bucket itself does. That
includes folder markers, empty objects whose keys end in `/` that tools
such as Spark leave for folders. When `FILES` counts any, a note says how many.

When the first line adds `(some rows are newer)`, the `OBSERVED` column
shows how long ago the oldest read in each row ended. See the
[`du` display rules](../../api/v1/spec/cli/commands/du.md).

Each row below the total names a prefix relative to the target. With
`-d 2`, the table includes both `phase3/` and `phase3/data/`. Use `-d 1`
for immediate children or `-d 0` for the total alone.

## Check it worked

Check the first row for the target you asked for. Then compare siblings.
Here `phase3/` comes before `technical/` because it holds more objects.
Its own children stay beneath it.

Use `--sort size` to put the largest sibling first. Without a depth or
sort flag, `du` can draw a tree of the largest items on a terminal.

## Next

- [Size and space on disk](../concepts/sizes.md)
- [Break down a bucket's cost](break-down-a-cost.md)
- [Browse a folder](browse-a-folder.md)
