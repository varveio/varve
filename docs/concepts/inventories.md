# Inventories

An inventory is one dated, saved listing of a disk, Bucket, folder or key prefix.
When you keep it locally, Varve can use its names and metadata to answer size questions offline.
Your descriptions and tags belong to registered paths in [the record](record.md).

## How it works

A storage can have several inventories and use at most one at a time.
Everyone reading from the inventory sees that selection. See
[The source of a figure](source-of-a-figure.md).

A *managed* inventory covers the whole disk or Bucket. Varve makes the listing and keeps it in the record's home.
When the listing goes into use, Varve uses it to update eligible registered paths.
For the effect of one unread folder on a whole-disk listing, see
[Lower bounds and unknown figures](sizes.md#lower-bounds-and-unknown-figures).

A listing imported from Swath is *external*. Varve reads its files where
you keep them. An external inventory can cover a single folder or prefix,
and you can put it in use on its own.

### How many listings Varve keeps

When Varve finishes a whole-storage listing and puts it in use, it can
delete older managed listings without prompting. A deleted ID no longer works.

| Retention setting | Whole-storage listings Varve keeps from its own runs |
| --- | --- |
| `latest` | The new listing alone |
| `two` (default) | The new listing plus the one it replaced if that was managed |
| `all` | Every listing |

Changing the setting, importing a listing or switching between listings
deletes nothing. Retention leaves imported files alone. See the
[retention rules](../../api/v1/spec/api/createInventory.md).

### What a listing costs

Listing a disk sends no requests to a cloud provider. Listing a Bucket
sends billable LIST requests. The price depends on the provider and
region.

If you schedule `varve inventory create archive`, budget for a full
listing on each run.

S3 returns up to 1,000 keys per LIST response. Swath lists several
key ranges at once, so the request count can exceed one per thousand
objects. For example, S3 would need at least 478 responses for the 477,714
objects in the first row.

| Bucket and run date | Objects | LIST requests | Estimated cost at $0.005 per 1,000 requests |
| --- | ---: | ---: | ---: |
| `1000genomes`, 2026-12-03 | 477,714 | 1,039 on the first run, 1,043 on the second | ~$0.005 per run |
| `noaa-gestofs-pds`, 2026-11-15 | 37,064,981 | 39,016 | ~$0.20 |
| `sentinel-cogs`, 2026-11-17 | 1,091,787,122 | 1,129,194 | ~$5.65 |

The first two runs used `varve inventory create 1000genomes`, which
lists through Swath. The `swath list` command measured the two larger buckets.
For the NOAA request count, see the [Swath run report](https://swath.varve.io/runs/noaa-gestofs-pds/).

The estimates use the S3 Standard request rate in US East (N. Virginia)
at the time of the runs. For your region's rate, see
[Amazon S3 pricing](https://aws.amazon.com/s3/pricing/).

## Example

With the default retention of two, a second whole-disk listing leaves
the first available. The example uses `jq` and an empty folder on a small disk.

Both runs save every name and size on the disk, including outside `lab`.
Allow several minutes. Each listing that goes into use changes the shared
figures and removes older managed listings beyond retention without asking.

<!-- example: seed=empty -->
```sh
mkdir lab
varve storage add lab --slug work
varve inventory create work
varve inventory create work
```

<!-- example: continue -->
```console
$ varve inventory list work --status completed -o json | jq -c '.items[] | {id, in_use}'
{"id":"inv_dc8rijb7hv7e7hege1pg","in_use":true}
{"id":"inv_dc8rijcbuj6r5s8d45tg","in_use":false}
```

Both IDs identify completed listings. Only the newer listing has
`in_use` set to `true`.

## What it does not do

An inventory holds names, sizes and dates. It contains no file contents,
so it cannot serve as a backup. It does not update itself when files change.

Listing leaves the source files and objects untouched.

## Related

- [List a whole storage](../guide/list-a-storage.md)
- [Import a listing](../guide/import-a-listing.md)
- [Switch the inventory in use](../guide/switch-inventories.md)
