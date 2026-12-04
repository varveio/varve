# RefreshRequest: rules

## inventory_id

A request that gives it and
no `source` reads from `inventory`. `refreshPath` says
what is checked and where the member is refused (*A
listing named* in spec/api/refreshPath-named-listing.md): on a root, for a path of
a Bucket, beside
`source: live` and beside `expected_inventory_id`. This
description gives those in no order and fixes no
`details.field`: which field a refused request names, with
`source` and every other member taken into account, is
settled by the one order `refreshPath` gives (check 4 of
*The order of the checks*, and *A listing named* in
spec/api/refreshPath-named-listing.md).

## Related rules

- [The order of the checks](../refreshPath-checks.md#the-order-of-the-checks)
- [A listing named](../refreshPath-named-listing.md#a-listing-named)
