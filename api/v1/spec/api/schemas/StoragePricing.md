# StoragePricing: rules

A table is as old as the release that carries it.

A Bucket has a price line when its provider, its location and
the settings the provider prices by are known and the table
has them: its `price_basis` is then `provider`. An S3 Bucket at
an endpoint of its own (it has the option `endpoint_url`) always
has one. An endpoint the server recognizes, by its host, as
that of Cloudflare R2, of Backblaze B2 or of Tigris is priced
with that service's table, built into the server as the others
are (`service` is `cloudflare-r2`, `backblaze-b2` or `tigris`),
each object by the class the service reports for it. The
`price_basis` of Cloudflare R2 and of Backblaze B2 is
`provider`. That of Tigris is `assumed`: its prices are those
of the Global / Single-Region tariff, and the Bucket's actual
placement, which is not recorded, may cost more. An endpoint
the server does not recognize has the `price_basis` `assumed`:
a service that
speaks S3 is not Amazon's and nobody can tell its prices from
its endpoint, so its objects are priced at Amazon S3's list for
us-east-1, each by the class the service reports for it and by
Amazon's rules for one object. At every endpoint the Bucket's
`options.region`, which at
an endpoint is what requests are signed for, has no part in it.
An Azure container is priced by the namespace of its storage
account too, flat or hierarchical, as the account told the
listing the figures come from. Where it did not, as in a listing
made before this was recorded, the rates are those of a flat
namespace and the `price_basis` is `assumed`; with the option
`assume_flat` they are the container's own.
A Bucket has no price line, and every object of it is unpriced,
when the region of an S3 Bucket of Amazon's, a GCS Bucket's
`location` and `location_type`, or an Azure container's
`region`, `account_kind` and `redundancy` are unknown, or
when the table has no line for those settings. A Bucket of a protocol
that takes no pricing settings and is not S3, such as `vercel_blob`, has none. A recorded Bucket uses
its recorded location. [Unsigned reads by URI](../getUsage.md#unsigned-reads-by-uri)
describe how an unrecorded Bucket supplies placement.

The price line and the cost of a Bucket at an endpoint the
server does not recognize, in a usage report. Two of its objects
are in classes Amazon's
list does not have, and are unpriced as under any list:

```yaml
pricing:
  service: aws-s3
  region: us-east-1
  dimensions: {}
  currency: USD
  rates_as_of: '2026-11-24'
  price_basis: assumed
estimated_storage_cost:
  monthly_usd: '1198.530033'
  billable_bytes: 55952687984740
  unpriced_objects: 2
  unpriced_bytes: 311388350185472
  price_basis: assumed
  objects_at_minimum: 0
```
