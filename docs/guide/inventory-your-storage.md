# Inventory your storage

List a bucket to measure its prefixes, then record what the team says each prefix holds, who owns it, and what still needs review.

## Before you begin

Choose one bucket you have permission to list. This example uses a hypothetical private S3 bucket with survey exports under `surveys/`. Substitute your bucket name for `example-archive` throughout and its region for `eu-west-1`.

For a private bucket, use credentials with the permissions for your provider. No Varve account needed. See [Bucket permissions](add-a-bucket.md#before-you-begin).

## 1. Create an inventory and check its coverage

Add the bucket to your local record. This command saves its address and region without contacting S3. Its objects stay untouched throughout the review.

<!-- example: seed=empty bucket=example-archive -->
```sh
varve storage add s3://example-archive --s3-region eu-west-1
```

Creating the inventory saves object names and metadata in local Parquet files. Listing a large bucket can take minutes, and the bucket owner pays for LIST requests.
When the new inventory goes into use, Varve can delete older local listings and prints a note explaining the [retention rules](list-a-storage.md#2-start-the-listing-and-wait).

Use the ID printed by `create` in the `show` command. The output below illustrates a run against a local stand-in for the example bucket.

<!-- example: continue -->
```console
$ varve inventory create example-archive
inv_dca678d3snnff0c4eahg completed (3 files, 36.0 MiB), in use
stderr> note: example-archive keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit example-archive --inventory-retention all
$ varve inventory show inv_dca678d3snnff0c4eahg
…
Coverage:   full
…
```

With `full` coverage, the listing reached all entries in scope. With `truncated` coverage, treat the size as a lower bound.

## 2. Compare prefixes by estimated cost

Read the inventory offline. The table ranks top-level prefixes by estimated monthly storage cost.

<!-- example: continue -->
```sh
varve du example-archive: -d 1 --sort cost
```

## 3. Record the team's handling decisions

The UK NCSC’s post-quantum migration guidance describes “forming a record of the data you hold (including its expected lifetime and its value to an adversary)”.
Its aim is to understand the estate. It calls for neither a formal asset register nor a detailed inventory of individual items. [NCSC migration guidance](https://www.ncsc.gov.uk/guidance/pqc-migration-timelines).

Ask the team responsible for `surveys/` what the exports contain, who owns them, and how long to keep them. Ask “What could someone learn or do with these exports if they obtained a copy?”

Here the team records its answer in the prefix description. Its example dates say the exports must stay confidential for three years after retention ends.

<!-- example: continue -->
```sh
varve edit example-archive:surveys/ --description "Survey exports. Individual responses could identify participants."
varve tag example-archive:surveys/ owner=research keep-until=2030-06-30 confidential-until=2033-06-30
```

The description applies to this prefix alone. The tags apply below it unless a nearer prefix sets the same key. Your descriptions and tags survive another listing.

## 4. Track the review

Mark the prefix reviewed in the record. If the team later moves these survey exports to a new storage location, it can change the tag to `status=migrated`.

<!-- example: continue -->
```sh
varve tag example-archive:surveys/ status=reviewed
```

## Check it worked

Group `example-archive:` by `owner`, the tag key you chose. Bytes under `surveys/` count toward `research` unless a nearer prefix sets another owner. The `—` row counts bytes with no `owner` tag.

<!-- example: continue -->
```sh
varve find example-archive: --group-by owner
```

Group by `status` to check progress. In this illustrative output from the same stand-in, 32 MiB carry the review tag and 4 MiB still have no status tag.

<!-- example: continue -->
```console
$ varve find example-archive: --group-by status
Inventory as of 2026-12-05 19:18 UTC · 0s ago
KEY     VALUE     PATHS  FILES      SIZE  COST/MO
status  reviewed      1      2  32.0 MiB     <$1*
status  —             1      1   4.0 MiB     <$1*
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
stderr> note: * includes amounts estimated using a fallback price list or an assumed tariff; actual prices may differ
```

### What this is not

Varve covers only the buckets and disks you add. Databases and SaaS services are outside that scope. Varve never reads file contents, detects sensitive data, inspects encryption, or finds owners.

An inventory is a point-in-time listing. It omits later writes, and this S3 listing excludes noncurrent object versions and delete markers.

Anyone who can read the inventory can see object names, which may themselves be sensitive. Protect the local inventory files and the descriptions and tags in your record.

Date tags such as `keep-until`, `confidential-until`, and `delete-by` are notes. Varve neither validates nor enforces their dates. It sets no retention or lock policy on your bucket and deletes nothing in your storage.

Your team assesses the risk, records its decision, and carries it out.

## Next

[Tag a path](tag-a-path.md).
