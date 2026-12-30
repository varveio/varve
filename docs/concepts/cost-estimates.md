# Cost estimates

`COST/MO` estimates one month of storage in US dollars for the objects
Varve can price. It lets you compare prefixes using the same rates. Your
provider bills the actual usage over time under your agreement.

## How it works

Live and saved listings use the same prices for the objects they count.
Varve uses public list prices built into the release, at the starting
volume tier. It picks a rate for the Bucket and storage class. Some
classes bill a minimum size or add metadata bytes, so the bytes that
contribute to cost can exceed the listed size.

The date in the estimate note is when Varve fetched the rates. If an
estimate uses tables fetched on different dates, the note gives the oldest
date. The listing has its own date. See [The source of a figure](source-of-a-figure.md).

`NOTICE` lists the sources and fetch dates. They include the AWS Price
List, the Google Cloud Billing Catalog API, the Azure Retail Prices API
and the public prices for Cloudflare R2, Backblaze B2 and Tigris. Azure
has different rates for a hierarchical namespace, which Varve uses when the
listing records one. An older listing that does not record the namespace is
priced as flat and marked `*`, unless `--azure-assume-flat` is set. List the
container again to price it by its own.

For Cloudflare R2 Standard storage, Varve uses $0.0185 per GB-month, the
price of a subscription started on or after January 1, 2027. A
pay-as-you-go subscription started before that date keeps $0.015 until
March 15, 2027, so until then its estimate is higher than its bill. A
contract keeps its own rates until it renews.
[R2 pricing](https://developers.cloudflare.com/r2/pricing/).

For a one-time anonymous read, Varve uses the S3 region of the listing or
the placement GCS returns to an unsigned bucket metadata request. If the
GCS bucket allows listing but keeps its placement private, its objects
are unpriced. A public Azure listing lacks the account region needed to
price a container. Record its region, account kind and redundancy to get
an estimate.

### The signs beside an amount

- `*` marks a fallback price list or an assumed tariff. Varve uses Amazon
  S3's `us-east-1` rates for an unrecognized S3 endpoint. For Tigris it
  assumes the Global / Single-Region tariff.
- `†` marks amounts where Varve prices S3 Intelligent-Tiering at
  Frequent Access and can tell that some objects may move to a colder,
  cheaper tier. Only the requested total and class rows in `du` can carry
  this mark. See the [`du` reference](../reference/cli/du.md).
- `≥` means the amount covers only what Varve could price at the rates
  shown. The listing may be incomplete or some objects may lack a price.
  A dash (`—`) means no amount is available.

One amount can carry several signs. A positive, fully priced amount under
one dollar appears as `<$1`. The notes below the table explain the
assumptions that apply to that result.

## Example

The example records `archive` at an unrecognized S3 endpoint. Adding it
saves the settings in the record and sends no provider requests.

<!-- example: seed=empty -->
```console
$ varve storage add s3://example-archive --slug archive --s3-region eu-west-1 \
    --endpoint-url https://objects.example.net
Added Bucket archive
…
Endpoint URL:           https://objects.example.net
Path-style addressing:  yes
Region:                 eu-west-1
Cost estimate:          at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ
…
stderr> …
```

The `Region` line gives the recorded region. The `Cost estimate` line
names the rate Varve will use. Amounts for this Bucket carry `*`.

## What it does not do

The estimate covers storage at rest. Requests, retrieval, egress,
free allowances, discounts and taxes affect the bill separately.
S3 Intelligent-Tiering also charges for monitoring and for the metadata
it adds in its archive tiers.

Deleting a prefix may save less than its estimate. Earlier versions,
delete markers or incomplete multipart uploads can remain billable.
Deleting objects before their minimum storage period can incur a charge
for the remaining days. Varve leaves those charges out of `COST/MO`.
[Cost calculation rules](../reference/topics/cost.md).

| Provider | Classes and minimum storage periods |
| --- | --- |
| [Amazon S3](https://aws.amazon.com/s3/pricing/) | Standard-IA and One Zone-IA: 30 days. Glacier Instant Retrieval and Flexible Retrieval: 90 days. Glacier Deep Archive: 180 days. |
| [Google Cloud Storage](https://cloud.google.com/storage/docs/storage-classes) | Nearline: 30 days. Coldline: 90 days. Archive: 365 days. |
| [Azure Blob Storage](https://learn.microsoft.com/azure/storage/blobs/access-tiers-overview) | On general-purpose v2 accounts, Cool: 30 days. Cold: 90 days. Archive: 180 days. |
| [Cloudflare R2](https://developers.cloudflare.com/r2/pricing/#minimum-storage-duration) | Infrequent Access: 30 days. |

Varve is not affiliated with, sponsored by or endorsed by the providers.
Product names are trademarks of their owners.

## Related

- [Break down a bucket's cost](../guide/break-down-a-cost.md)
- [Total sizes by owner](../guide/total-by-owner.md)
