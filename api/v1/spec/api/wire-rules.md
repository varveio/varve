# Wire rules

These rules apply across HTTP operations.

## Errors

Every failure has one body, `{"error": {code, message,
details, request_id}}`, declared once as the default response.
A program reads `code`. The `message` is for a person and may change.

## Present or null

In a response a field is always present, and null when it has no value.
A member may be left out where the contract says so. See [Left out, null or empty](stability.md#left-out-null-or-empty) for its meaning.

In a patch an absent member is unchanged, null removes, and a value sets (JSON Merge Patch, RFC 7386).

## Paging

A list takes `limit` and `cursor` and returns `items`, `total` and `next_cursor`.
`next_cursor` is null on the last page. A cursor is opaque and is valid only with the request that issued it.

## Lists in the query string

A query parameter that takes a list is given once per element, in order: `include=tags&include=timeline` is `["tags","timeline"]`.
Each value is one element as written. A comma is part of it and never separates two.
Given once with an empty value, a list parameter marked `allowEmptyValue` is the empty list: `include=` is `[]`.
A parameter written without `=` has an empty value, as form decoding reads it.
An absent parameter is an absent member, and the parameter says what that means.

## Times

An answer always writes a time in RFC 3339 in UTC with nine fractional digits, as in `2026-11-25T16:48:41.192735911Z`.
Nothing a source gave is rounded away, and two times compare as text.
A request spells a time as a `TimestampInput`.

## IDs and slugs

An ID is a type code, an underscore and twenty characters.

| Resource | ID prefix |
|---|---|
| Filesystem | `fs_` |
| Bucket | `bk_` |
| Machine | `mch_` |
| Cloud account | `ca_` |
| Inventory | `inv_` |

A request may write ID letters in either case, including the type code. Both spellings name the same resource.
The server always answers an ID in lowercase.

Every resource but an inventory also has a `slug`, the handle a person types.
An inventory has none and is named by its ID alone.
Wherever a route names a resource, one path segment takes either, and an inventory's takes its ID.
A slug can never have the shape of an ID.

## Paths

A path is relative to its storage, and the root is the empty string.
In a Filesystem it is components joined by `/`, with no leading or trailing slash.
In a Bucket it is the literal key or key prefix, so `runs/42` and `runs/42/` are two paths.
A path travels in the query string or in a body, never as part of the URL path.

## Above and under

Inheritance, `nearest_descendants` and `own` all use the same test for whether one registered path is *above* another in the same storage.
The root is above every other path. The *nearest* path above is the longest.

| Within the same storage | When a non-root path is above another path | Example |
|---|---|---|
| Filesystem | Its components are the first components of the other path, and the other has more components. | `atlas` is above `atlas/runs/42` and not above `atlas-old`. |
| Bucket | It ends in `/`, and the other path starts with it and is longer. | `runs/` is above `runs/42`, while `run` and `runs` are above nothing. |

Selecting the paths *at or under* a Bucket path (`under_path`) tests whole components of the key.
The selector `run` selects `run`, `run/` and `run/42`, and is above none of them. It never selects `runs/42`.
A path that ends in `/` selects every key that begins with it: `runs/` selects `runs/42`.

## Tag and attribute keys

A key starts with a lowercase letter or digit. Its characters are lowercase letters, digits, `.`, `_` and `-`.
Values are free text.

Varve itself writes keys that begin `varve.`.
A request may read, filter and group by one, and may not set or remove one.

## Varve's own paths

Varve registers the folder that holds its own record, and folders inside it, and writes `varve.` tags on them.
They are registered paths like any other, with one difference.

Whole-record operations leave out paths at or under the record folder unless `include_varve` is true.
These operations are `queryPaths` and `queryPathsGet` without a storage or a machine path in its filter, `listTagKeys` and `listTagValues`.
Every operation that names a storage shows them as it shows any path.

## Sizes

Wherever a size appears, there are two figures.
`size_bytes` sums lengths, the figure `ls -l` and a provider show. It means the same on every storage.
`allocated_bytes` is space on disk as `du` reports it, and is null where the storage has no such figure (a Bucket).
An order or a filter by either is by that figure alone, wherever it is offered.

Either figure is null where unknown, never a guess and never a 0 standing for an unknown value.
A path's shown size is its space on disk on a Filesystem and its length on a Bucket.
The key for that size is `size` in `PathSort`, `PathListSort`, `EntrySort`, `UsageSort`, `PathFilter.query` and the ranking of group values (`group_sort`).

A size that is a sum follows the rule of a `Measure` ([*A sum of what is known*](schemas/Measure.md)).
A listing of names alone records no length, so where it lists a file its `size_bytes` is null.
In this version a listing of a Filesystem's names alone is not put in use (`use_error` is `INVENTORY_NOT_USABLE` with the reason `unreadable`), so `listEntries` and `getUsage` do not read it.

Counts and sizes are JSON numbers. Above 2^53 a JavaScript client rounds them.

## Four words for what a number covers

| Word | What it covers |
|---|---|
| `entry` | The file or object at exactly this address. |
| `subtree` | Everything at or under this address. |
| `direct` | The files whose parent folder is this one. |
| `own` | The subtree less the subtrees of the registered paths below it. |

## Estimated cost

Where an answer gives the cost of keeping a set of a Bucket's objects stored, the member `estimated_storage_cost` holds an `EstimatedStorageCost`.
It covers a month of storage at rest only, at the provider's public list price for the Bucket's location, in US dollars.

For a Bucket at an S3-compatible endpoint of its own, use the list price of the service the server recognizes the endpoint as.
If the server recognizes none for that endpoint, use Amazon S3's list price for us-east-1 instead (`StoragePricing`).
A cost at a fallback price list or at an assumed tariff says so (`price_basis`).

It is no bill: it has no requests, no retrieval, no egress, no discount, no free tier and no charge for deleting early.
The prices are tables built into the server. A `StoragePricing` beside the costs says which table was read and the day it was fetched.
A cost is null where there is none to state, and what could not be priced is counted, never left out in silence.

## Names of operations

An `operationId` says what happens to the record, since a generated client turns it into a method.

| Operation name | What happens |
|---|---|
| `create…` and `delete…` | Varve makes or deletes the thing itself (an inventory). |
| `add…` and `remove…` | Varve changes the record of something that exists elsewhere (a storage, a cloud account). The operation leaves that thing untouched. |
| `register…` and `unregister…` | These name operations on a path. |
| `relink…` | Varve moves a path's record to another path of its storage and touches nothing in it. |

No `operationId` says `create` or `delete` of a thing in storage, because no operation creates or deletes one.
