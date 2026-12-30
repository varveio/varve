# getUsage: rules

The operation totals a folder or key prefix from the source the request selects.

## Which source

| Source and storage | What the operation reads or returns |
|---|---|
| Omitted `source` or `source=inventory`, inventory in use | Read the selected inventory. |
| Omitted `source` or `source=inventory`, no inventory in use | Return `INVENTORY_REQUIRED` with reason `no_inventory` without reading storage. |
| `source=live`, reachable Filesystem on the server's own machine with live listing enabled | Walk the requested folder once and write nothing. |
| `source=live`, Bucket with live listing enabled | List the requested prefix once and write nothing. |

For a live answer, `inventory_id` is null and `observed_at` dates the end of the read. Live and inventory reads of a recorded Bucket use the same price line and per-object class minimums, except that a live listing of an Azure container is priced by the namespace its storage account reports then. A live read of one key, and a listing whose account does not report its namespace, use the one the inventory in use records. Each prices the objects its listing counted, including when a time limit stopped the listing.

## Unsigned reads by URI

`getPublicBucketUsage`, `getPublicBucketPathPatterns` and `listPublicBucketEntries` accept the provider URI with its literal prefix. Each returns the requested `uri` and includes `storage_id` only for a recorded match. Ambiguous matches fail before contacting a provider. A single match must permit live listing. All provider requests, including retries, are unsigned.

The first request for an unrecorded S3 read starts in `us-east-1`, or the region the request gives as `option=region=REGION` ([`option`](../../openapi/components/parameters.yaml)). With automatic selection it retries one region redirect using the validated AWS region supplied by S3. The response includes the region used. A failed discovery returns `STORAGE_UNREACHABLE` with the message `S3 region discovery failed for URI. Retry with --s3-region REGION.` Transient provider errors identify the Bucket in `details.uri`. A `uri` whose protocol has no reads without credentials is refused with `INVALID_REQUEST`. Azure preserves `STORAGE_NOT_LISTABLE` for unsupported walks. These reads use provider endpoints and save nothing.

For an unrecorded Bucket, usage and entry estimates use the S3 region of the successful read or the GCS location, location type and dual-region members available from an unsigned bucket metadata request.
The lookup timeout is two seconds or one tenth of the supplied read budget, whichever is shorter. If GCS metadata is unavailable, the listing can still succeed.
Entry pages reuse the first page's placement, including an unknown GCS location.
Azure's public container listing does not establish the account region required for pricing. Missing placement or an unknown price line leaves objects unpriced under the existing [price-line rules](schemas/StoragePricing.md).

## How long a live read takes

Without `max_duration_seconds`, a live walk has no fixed time limit.
A live request for a path below a folder of a Filesystem that is on another filesystem is refused with `INVALID_PATH` and the `reason` `nested_mount`. The folder at its top is answered, with that `issue`.

If `source=live` and a positive `max_duration_seconds` stops the walk, return lower bounds with `coverage=truncated` and no `unread_entries_only`.
If the caller cancels the live read, return no figures.

## Inventory coverage

A path under which the inventory lists nothing is no failure: its counts
and known sizes are 0 and it has no children. For a listing of one
prefix, this rule holds only at or below the prefix. Ancestors can have
partial figures, and unrelated paths are refused with
`INVENTORY_NOT_USABLE` and reason `outside_prefix`.
[What is read while it is in use](commitInventory-prefix.md#what-is-read-while-it-is-in-use)

## Stored totals

An inventory analysis (`analyzeInventory`) stores, for a Bucket's root and
each registered path, the figures of the whole subtree and of the
path's own files. They are complete while the inventory in use, its
manifest and the registered paths are those they were analyzed for, and
the class minimums of the Bucket's price line those they were counted
at. Registering and unregistering a path keep them complete, but in
the cases `analyzeInventory` names (*When stored totals are cleared*). Figures that are
not complete are not used. Neither are those of a path that holds a
registered path whose registration could not store its totals: such a
path is answered as one whose figures are not complete.

An inventory read of the root or of a registered key prefix, an
automatic registration among them (*Automatic registrations* in
wire-rules.md), is answered from its stored totals, without reading the
listing, when they are complete and hold all it asks. They hold all it
asks when the request has no `query`, no `view`, and a `depth` of 0 or
1. Its parts must be among `unfiltered`, `ages`, `size_bands`, `types`,
`described`, `tags`, `kinds`, `space`, `timeline` at `month`, `quarter`,
`year` or `auto`, and `panel_path` where the path does not hold one
folder alone. Its figures are those a read of the listing gives, but
that:

- `children` lists the 256 largest by size; where it leaves some out, a
  `sort` other than `size` or `file_size` is not answered from them,
  those 256 not being the first of that order;
- past 8,192 extensions under a path, `types` keeps those first by the
  fixed order of *What it stores* in analyzeInventory.md and says so in
  `capped`, where a read of the listing keeps more. An extension it
  names has its whole figures;
- `timeline` at `auto` takes the finest of a month, a quarter and a
  year that shows the window in at most 60 bins;
- no row has `row_observed_at` or `observed_at`.

A request that the stored totals do not answer whole reads the
listing under the path, one by one or summed by key prefix. That read
takes at most 100,000,000 files of the inventory, and at most 5,000,000
on a read-only server ([`Server`](schemas/Server.md#a-read-only-server)).
The files are counted by the path's stored count, or by a count the
record holds of a folder holding it where that is within the limit.
Else they are counted from where the keys under the path lie in the
inventory, which reads none of them. A read whose files neither counts
is made, within the time a request reads for. The limit is of what the
request reads: a small path of a large Bucket is read. Above that limit,
where `file_count` is the path's own count and `file_count_exact` is true:

| Request | Answer |
|---|---|
| Parts the stored totals do not hold: `median_bytes`, `largest_one_percent_size_bytes`, `largest_files`, `inspection`, `hints`, a `timeline` at `hour`, `day` or `week`, and `panel_path` where the path may hold one folder alone | The rest from the stored totals; `unavailable_parts` names those left out. |
| A `query`, a `depth` above 1, `view=largest`, or a `sort` other than `size` or `file_size` where the stored totals leave child folders out, of the root or a registered path whose stored totals are complete, or of a path the next row answers whole | `USAGE_READ_LIMIT` with reason `detail_not_stored`. |
| Any other request of a path that is not registered, which the complete stored totals of the nearest registered path above it name as one of its child folders | The path whole, from that entry, with `totals_only`: `subtree`, `folder_markers`, `classes`, the costs, `registered`, `unregistered`, and the parts `described`, `tags`, `kinds` and `unfiltered` as a read of the listing gives them. `direct` has a null file count, sizes and cost, and the answer has no `children`, whatever `depth`. `unavailable_parts` names every other part asked for, and `panel_path`. |
| Any other request of a path that is not registered: it has no stored totals | `USAGE_READ_LIMIT` with reason `not_registered`. An inventory analysis stores its totals: it registers every folder this large (`analyzeInventory`, `register_min_objects`). Only an analysis with `register_min_objects` null or above the folder's count of objects, or of a truncated listing, leaves it to be registered by hand. |
| Any request of the root or a registered path whose stored totals are not complete | `USAGE_READ_LIMIT` with reason `not_analyzed`. An inventory analysis answers it, or what of it the stored totals hold. |

While an imported listing of one prefix is in use, which no inventory analysis reads (`analyzeInventory`, reason `outside_prefix`), the last two rows answer reason `prefix_listing` instead: no analysis stores totals that answer it.

A read of the listing, of a Bucket or a Filesystem, from the inventory
or live, holds the figures of at most 300,000 folders at once, 40,000
on a read-only server. It holds the child folders, and the folders under
them that a `depth` above 1 or `view=largest` lists. A folder counts
once for each of the read's workers that reads keys of it. A `depth` of
0 holds none, unless it asks for `view=largest`, `inspection`, `hints`
or `panel_path`, which read the child folders. A read that would hold
more stops. Where the stored totals answer the request in part, or
leave out child folders that `all_children=true` asks for, the answer
is theirs, as above the limit of files. Otherwise the request is
`USAGE_READ_LIMIT` with reason `many_folders`, `limit_folders` and
`limit_files` that server's limits, and no `file_count` or `file_count_exact`.

An answer from stored totals takes them, the registered paths it counts
by and the inventory in use from one snapshot of the record. Where that
inventory, or its version, is no longer the one the request began with,
the request is read again; where it keeps changing, the answer is
`UNAVAILABLE`.

A Filesystem has no stored totals, and its usage reads the listing.

## Select the result

The three parameters are apart: `depth` says how far down `children`
goes, `sort` orders `children` and `classes`, and `view` adds `largest`;
none of them changes what another governs, and no two of them are
refused together. A request without `view` is answered without
`largest`, and with every other member as it is with it.

An answer read from the listing lists every folder or key prefix in
`children`. An answer from stored totals lists 256 at most: the first
256 in the order `sort` gives, and `children_left_out` counts the rest,
with every file under them. With `all_children=true`, where it would
leave some out, the listing is read instead, as where the stored totals
do not answer. Only above the limits of that read, of files and of
folders, is the answer from stored totals given with
`children_left_out`. A child's own `children`, at a `depth` above 1,
lists every one.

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
