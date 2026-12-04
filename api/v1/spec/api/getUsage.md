# getUsage: rules

The operation totals a folder or key prefix from the source the request selects.

## Which source

| Source and storage | What the operation reads or returns |
|---|---|
| Omitted `source` or `source=inventory`, inventory in use | Read the selected inventory. |
| Omitted `source` or `source=inventory`, no inventory in use | Return `INVENTORY_REQUIRED` with reason `no_inventory` without reading storage. |
| `source=live`, reachable Filesystem on the server's own machine with live listing enabled | Walk the requested folder once and write nothing. |
| `source=live`, Bucket with live listing enabled | List the requested prefix once and write nothing. |

For a live answer, `inventory_id` is null and `observed_at` dates the end of the read.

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

## Select the result

The three parameters are apart: `depth` says how far down `children`
goes, `sort` orders `children` and `classes`, and `view` adds `largest`;
none of them changes what another governs, and no two of them are
refused together. A request without `view` is answered without
`largest`, and with every other member as it is with it.

`include` adds the parts the browser's overview page shows
besides these, each the member of the answer that has the name
of the token which asks for it (`UsagePart`, `UsageParts`):
`include=tags,timeline` adds `tags` and `timeline`, and nothing
is counted for a part not asked for, which the answer does not
have. Asking for a part changes no other member. The filters
`tag`, `size_band`, `extension`, `modified_at_gte` and
`modified_at_lt` keep the files that match every one of them
given; one not given keeps every file. Every
count, size and cost of the answer is then of the files they
keep, but for what the listing says whatever the filters keep:
`inventory_id`, `observed_at`, `coverage`, `unread_entries`,
`unread_entries_only`, `kind`, `entry`, and the parts
`unfiltered`, `kinds` and `space`. A path of a Bucket that names
one object (`kind`) takes neither: with a part or a filter it
is `INVALID_PATH`.
