# getUsage: rules

The operation totals a folder or key prefix from the source the request selects.

## Which source

| Source and storage | What the operation reads or returns |
|---|---|
| Omitted `source` or `source=inventory`, inventory in use | Read the selected inventory. |
| Omitted `source` or `source=inventory`, no inventory in use | Return `INVENTORY_REQUIRED` with reason `no_inventory` without reading storage. |
| `source=live`, reachable Filesystem on the server's own machine with live listing enabled | Walk the requested folder once and write nothing. |
| `source=live`, Bucket with live listing enabled | List the requested prefix once and write nothing. |

For a live answer, `inventory_id` is null and `observed_at` dates the end of the read. Live and inventory reads of a recorded Bucket use the same price line and per-object class minimums. Each prices the objects its listing counted, including when a time limit stopped the listing.

## Unsigned reads by URI

`getPublicBucketUsage`, `getPublicBucketLayouts` and `listPublicBucketEntries` accept the provider URI with its literal prefix. Each returns the requested `uri` and includes `storage_id` only for a recorded match. Ambiguous matches fail before contacting a provider. A single match must permit live listing. All provider requests, including retries, are unsigned.

The first request for an unrecorded S3 read starts in `us-east-1`, or the requested `s3_region`. With automatic selection it retries one region redirect using the validated AWS region supplied by S3. The response includes the region used. A failed discovery returns `STORAGE_UNREACHABLE` with the message `S3 region discovery failed for URI. Retry with --s3-region REGION.` Transient provider errors identify the Bucket in `details.uri`. GCS takes the bucket name. Azure takes the storage account and container and preserves `STORAGE_NOT_LISTABLE` for unsupported walks. These reads use provider endpoints and save nothing.

For an unrecorded Bucket, usage and entry estimates use the S3 region of the successful read or the GCS location, location type and dual-region members available from an unsigned bucket metadata request.
The lookup timeout is two seconds or one tenth of the supplied read budget, whichever is shorter. If GCS metadata is unavailable, the listing can still succeed.
Entry pages reuse the first page's placement, including an unknown GCS location.
Azure's public container listing does not establish the account region required for pricing. Missing placement or an unknown price line leaves objects unpriced under the existing [price-line rules](schemas/StoragePricing.md).

## How long a live read takes

Without `max_duration_seconds`, a live walk has no fixed time limit.
If `source=live` and a positive `max_duration_seconds` stops the walk, return lower bounds with `coverage=truncated` and no `unread_entries_only`.
If the caller cancels the live read, return no figures.

## Inventory coverage

A path under which the inventory lists nothing is no failure: its counts
and known sizes are 0 and it has no children. For a listing of one
prefix, this rule holds only at or below the prefix. Ancestors can have
partial figures, and unrelated paths are refused with
`INVENTORY_NOT_USABLE` and reason `outside_prefix`.
[What is read while it is in use](importInventory-reads.md#what-is-read-while-it-is-in-use)

## How much a read holds

A read of the listing, of a Bucket or a Filesystem, from the inventory
or live, holds the figures of at most 300,000 folders at once, 40,000
on a read-only server ([`Server`](schemas/Server.md#a-read-only-server)).
It holds the child folders, and the folders under them that a `depth`
above 1 or `view=largest` lists. A folder counts once for each of the
read's workers that reads keys of it. A `depth` of 0 holds none, unless
it asks for `view=largest`, `inspection`, `hints` or `panel_path`, which
read the child folders. A read that would hold more stops, and the
request is `USAGE_FILE_LIMIT` with reason `many_folders` and
`limit_folders` that server's limit. A `depth` of 0 answers the totals,
and `listEntries` lists the folders by name, a page at a time.

## Select the result

The three parameters are apart: `depth` says how far down `children`
goes, `sort` orders `children` and `classes`, and `view` adds `largest`;
none of them changes what another governs, and no two of them are
refused together. A request without `view` is answered without
`largest`, and with every other member as it is with it.

`include` adds the parts the browser's overview page shows
besides these, each the member of the answer that has the name
of the token which asks for it (`UsagePart`, `UsageParts`):
`include=tags&include=timeline` adds `tags` and `timeline`, a
list as [*Lists in the query string*](wire-rules.md#lists-in-the-query-string)
says, and nothing
is counted for a part not asked for, which the answer does not
have. Asking for a part changes no other member. `query`
keeps the files that meet it (`UsageQueryParam`); absent, it keeps
every file. Every count, size and cost of the answer is then of
the files it keeps, but for what the listing says whatever the
query keeps:
`inventory_id`, `observed_at`, `coverage`, `unread_entries`,
`unread_entries_only`, `kind`, `entry`, and the parts
`unfiltered`, `kinds` and `space`. A path of a Bucket that names
one object (`kind`) takes neither: with a part or a query it
is `INVALID_PATH`.
