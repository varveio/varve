# EstimatedStorageCost: rules

Each object is priced by its storage class, at the first-tier
price of that class at the place of the Bucket's price line, by
the provider's own rules for one object: some classes bill a
small object as a least size, and an archive class adds a fixed
number of bytes to each. `billable_bytes` has both. Which prices
those are is said once beside the costs, in a `StoragePricing`.

**What could not be priced is counted.** An object is *unpriced*
when the listing records no storage class or no length for it,
when the table has no price by the gibibyte for its class, and,
every object alike, when the Bucket has no price line
(`StoragePricing`). It is never priced at another class's rate.
It adds nothing to `monthly_usd` and `billable_bytes` and is
counted in `unpriced_objects`: so whenever that count is above
0, `monthly_usd` is the cost of a part and a lower bound of the
whole, and no client shows it as the whole. It is a lower bound
as well wherever the sizes beside it are: under a coverage of
`truncated`, or a `truncated_count` above 0.

In grouped totals the set is the files of a value's paths,
which may be in several storages and not all in a Bucket. The
files of a path with no known cost, a Filesystem's among them,
are unpriced whole and counted here as any unpriced object is
(`PathGroup`, *Cost* in spec/api/schemas/PathGroup.md).

## objects_at_minimum

0 when no priced object is billed up to a least size: when
every one is at or above it, when its class has none, and
when no object of the set was priced. An unpriced object is
never counted here.
`{"monthly_usd":"3.000000","billable_bytes":1024,"unpriced_objects":0,"unpriced_bytes":0,"price_basis":"provider","objects_at_minimum":5}`
says that 5 files are smaller than their class's minimum
size and billed at it. The minimum is a threshold of the
provider's billing. It is no lower bound of a reading: what
says that a cost is a lower bound is `unpriced_objects` and
the coverage beside the cost, and never this count. In
grouped totals it is the sum of the counts of the paths that
added an amount. Experimental.

## Related rules

- [StoragePricing](StoragePricing.md)
- [Cost in grouped totals](PathGroup.md#cost)
