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
For `listPaths`, `queryPaths` and `queryPathsGet`, a cursor ending at a path longer than 1024 bytes may return `INVALID_CURSOR` if that registration has since been removed, even if the path was registered again, or if the server that issued it has since stopped.

An answer of everything there is, which the server's version bounds, has `items` alone and takes neither parameter: `listProtocols` and `listReportFormats`.
Such an answer is never cut, and its schema is a `…List`; one that is paged is a `…Page`.

## Long work is polled

Work that reads or lists a whole storage can take minutes or hours, so no request waits for it.
The operation makes the checks that need no such read, starts the work, and answers at once with what to poll. The server carries the work on, whether or not the client stays.

| Operation | What it answers | Poll | Ended when |
|---|---|---|---|
| `createInventory`, `resumeInventory` | The inventory, active | `getInventory` | `status` is `completed`, `failed`, `canceled` or `interrupted` |
| `refreshMachine` | An item for each disk, with its inventory | `getInventory` for each | The same |
| `commitInventory` | The inventory, active | `getInventory` | The same |
| `analyzeInventory` | The inventory in use, its `analysis` active | `getInventory`, with the `id` of that analysis as `analysis` | `analysis.status` is one of the same four, or `analysis` is null or has another `id` ([how long it is kept](analyzeInventory.md#how-long-it-is-kept)) |

- An active status is `pending`, `running` or `canceling`. `progress` beside it shows how far the work has got.
- The first answer decides only what is refused before the work starts. What the work finds wrong is in the `error` of what is polled, in the shape of any error, with the code and the details a refusal would have.
- A repeat of the request while the work runs starts nothing. It answers the same work, with `created` or `changed` false, with two exceptions: `resumeInventory` refuses it with `INVENTORY_NOT_RESUMABLE` (409), and `createInventory` refuses a report conversion [that is not pinned](createInventory.md#check-the-request) with `INVENTORY_IN_PROGRESS` (409). A request for other work in its place is `INVENTORY_IN_PROGRESS` (409).
- `cancelInventory` asks the work to stop, and answers at once too. The work can still complete.
- No such work has a time limit. When the server stops, the work ends `interrupted`. An analysis is then not known (`analysis` null), and the client runs it again.
- A client polls about once a second. A poll that gets no answer, or 502, 503 or 504, says nothing of the work, which goes on: the client asks again, less often each time.

`refreshPath` and `completePathRefresh` read one folder, within limits, and answer when they are done.

## Addresses

An address names a resource, then at most what is done to it or read of it. Every address is of one of these shapes:

| Address | Names | Every such address |
|---|---|---|
| `/COLLECTION` | All of a kind | `/storage`, `/paths`, `/tag-keys`, `/machines`, `/cloud-accounts`, `/inventories`, `/protocols`, `/report-formats` |
| `/COLLECTION/{ONE}` | One of them, in a path segment of its own ([IDs and slugs](#ids-and-slugs)) | `/storage/{storage}`, `/machines/{machine}`, `/cloud-accounts/{cloud_account}`, `/inventories/{inventory}` |
| `…/{ONE}/COLLECTION` | All of a kind that belong to that one | `/storage/{storage}/paths`, `/storage/{storage}/inventories`, `/storage/{storage}/drop-offs`, `/storage/{storage}/drop-offs/{handle}/files`, `/tag-keys/{tag_key}/values` |
| `…/{ONE}/path` | One path of that storage, named by `path` in the query string or the body ([Paths](#paths)) | `/storage/{storage}/path` |
| `/record` | The record | `/record` |
| `/record/PART` | A part of the record | `/record/machine` |
| `…/{ONE}/ACTION` | An action on that one | `/storage/{storage}/check`, `/storage/{storage}/marker`, `/machines/{machine}/refresh`, `/inventories/{inventory}/cancel`, `/inventories/{inventory}/resume` |
| `…/path/ACTION` | An action on that path | `/storage/{storage}/path/refresh`, `/storage/{storage}/path/relink` |
| `…/ACTION/STEP` | A step of an action whose reading the client does | `/storage/{storage}/path/refresh/begin`, `/storage/{storage}/path/refresh/complete` |
| `…/COLLECTION/ACTION` | An action that names none of the collection's members in its address | `/storage/check`, `/paths/query`, `/storage/{storage}/paths/batch`, `/storage/{storage}/inventories/commit`, `/storage/{storage}/inventories/analyze` |
| `…/{ONE}/READING` | What is read of that one | `/storage/{storage}/entries`, `/storage/{storage}/usage`, `/storage/{storage}/path-patterns`, `/machines/{machine}/usage`, `/machines/{machine}/mounts`, `/machines/{machine}/filesystem-check` |
| `/public-bucket/READING` | The same of a public Bucket that is not in the record, named by `uri` in the query string | `/public-bucket/entries`, `/public-bucket/usage`, `/public-bucket/path-patterns` |

An ACTION or a STEP is a `POST` and nothing else, and a READING a `GET`. Where the ACTION on a collection could be a member's slug, only the `POST` is the action: `GET /storage/check` reads the storage whose slug is `check`.
A path in a storage, or a file's name in a drop-off, is no segment ([Paths](#paths)).

## Lists in the query string

A query parameter that takes a list is given once per element, in order: `include=tags&include=timeline` is `["tags","timeline"]`.
Each value is one element as written. A comma is part of it and never separates two.
Given once with an empty value, a list parameter marked `allowEmptyValue` is the empty list: `include=` is `[]`.
A parameter written without `=` has an empty value, as form decoding reads it.
An absent parameter is an absent member, and the parameter says what that means.

## Times

An answer always writes a time in RFC 3339 in UTC with nine fractional digits, as in `2026-11-25T16:48:41.192735000Z`.
Varve truncates every time it keeps to the microsecond, its own and those a source gave, so the last three digits are zeros. It never rounds a time up.
A time that an earlier release recorded is cut to the microsecond when the record is converted. Two times compare as text.
A request spells a time as a `TimestampInput`, which is read as given.

## IDs and slugs

An ID is a type code, an underscore and twenty characters.

| Resource | ID prefix |
|---|---|
| Filesystem | `fs_` |
| Bucket | `bk_` |
| Machine | `mch_` |
| Cloud account | `ca_` |
| Inventory | `inv_` |
| Analysis of an inventory, which no operation is addressed by | `ana_` |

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
A path travels in the query string or in a body, never as part of the URL path. So does a file's name in a drop-off.

## A Bucket path without its final slash

In a Bucket, `runs/42` is the object with that key and `runs/42/` is the key prefix, and both may exist.
A client often names a key prefix without its final slash.

**Reads decide which is meant.** `listEntries`, `getUsage`, `getPathPatterns` and `getPath`, given a path of a recorded Bucket other than the root without a final `/`:

1. Answer for that key when something is at it: a registration of exactly that path, or an object with exactly that key in the inventory in use.
2. Otherwise answer for `PATH/` as if it had been given, when the inventory in use proves that it has no object with the key and `PATH/` is registered or a key in that inventory begins with it. With no inventory in use, nothing is known to be at the key, and a registered `PATH/` is answered for.
3. Otherwise answer for the key as given: a refusal such as `PATH_NOT_REGISTERED`, or a usage of a key with no object.

The answer names the path it answered for: `path` in `Path`, `PathUsage`, `EntryPage` and `PathPatterns`, and `details.path` in a refusal.
So a client always sees that `runs/42` was read as `runs/42/`, and a read is never answered for the key prefix where the object is known to exist.
`exact: true` takes the path as given, and reads no inventory to decide it.

A read decides from the record first. It reads the inventory in use only where the record does not register the key: one lookup of the key in the version in use, and, where `PATH/` is not registered, a page of one entry under `PATH/`.
Only a proof of absence counts: where the inventory cannot say whether the key is there (its listing left out that part of the Bucket, it cannot be read, or the key lies outside an imported prefix), the path is the key as given, and a read-only server does not keep the answer.
A read-only server does not read an inventory kept in an object store, and decides nothing from it: a read that would look the key up there answers `READ_ONLY` with `reason` `remote_inventory` (*No object store read* in [schemas/Server.md](schemas/Server.md#a-read-only-server)).
So which path a read answers for can depend on what the inventory in use can prove.

Where the inventory in use decided, the read then checks that the path still means what it did.
Where the same inventory, at the same version, is in use, it holds: putting an inventory in use, or publishing a version of it, is never undone to an earlier state.
Where another is in use, the read decides again, with a lookup, and holds where the path is the same and the answer was read from the inventory now in use.
Otherwise it reads again; where the path's meaning changes under three reads in turn, it is `UNAVAILABLE`.
So versions published while a read answers, such as refreshes of other folders, cost one lookup and never another read, unless they change what the path means.
A decision the inventory did not make, from registrations alone, is not checked: a registration made while a read answers is seen by the next read.
A read with `source: live` takes its path as given: only an inventory says that a key is absent.
A page's cursor names the path it was issued for, so a cursor given with a key it now names is `INVALID_CURSOR` (`listEntries`).

**Writes take the path exactly as given.** `registerPath`, `updatePath`, `unregisterPath`, `refreshPath`, `relinkPath` and `applyPathBatch` act on the path they are given, and register, change or refuse that key.
Where `unregisterPath`, `refreshPath` or `relinkPath` refuses a Bucket path without its final slash with `PATH_NOT_REGISTERED` and a read would answer for `PATH/`, `details.folder_path` names `PATH/`, so that a client can name it deliberately. Finding it reads the inventory in use as a read does.
A write never acts on `PATH/` when given `PATH`.

`under_path` already selects `PATH/` and what is under it (*Above and under*).
A Filesystem's path names one entry whatever it is, and is always as given.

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

## One name for one value

A value has one name wherever it is sent.

| Name | Value |
|---|---|
| `manifest_digest` | The SHA-256 of a manifest, as `ManifestDigest` writes it. `patch_manifest_digest` is that of a refresh patch. |
| `size_bytes`, `file_count` | The bytes and the number of a set of files or objects, a Bucket's objects too. `total_bytes` is the capacity of a mounted filesystem. |
| `started_at`, `finished_at` | When the thing that has them began and ended. `listing_started_at` and `listing_finished_at` are the listing's own times, which can be earlier than the inventory's. |
| `reader` | Who reads a storage, a Bucket or a Filesystem (`StorageReader`). |

No answer names a flag of the command line, and no message of the server does: a message names the request's member, and the command line puts its flag in place of it.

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

## Automatic registrations

`analyzeInventory`, by its rules of automatic registration (`register_min_objects`, `register_parents`), registers folders of a Bucket so that each has stored totals (`Path.registration_method` `object_count` or `parent`).
An automatic registration exists for those totals: no person registered the folder.

An automatic registration is a registered path, but an operation hides it unless the request asks for automatic registrations: with `include_automatic`, or a `query` that reads `registration_method` or `automatic`.
Asked for, it is answered as the registered path it is, with its `registration_method`, so that a client tells it apart from a registration a person made.
Hidden, it is answered as the folder would be with no row at all.

So, by default:

- the lists of registered paths hide them: `queryPaths`, `queryPathsGet`, `listPaths` (also where `nearest_descendants` chooses the first registered path on a branch, which is then the first manual one), `listTagValues` with the effective basis, and the counts, examples and nearest registration of `getRecord`'s status;
- `PATH_NOT_REGISTERED` names the nearest manual registration in `nearest_registered_path`;
- `getPath` and `relinkPath` refuse one with `PATH_NOT_REGISTERED`, as they refuse a folder that is not registered, and change nothing;
- `listEntries` gives its entry a null `registration`, and orders and continues a page sorted by `registered` as for a folder with no row;
- `refreshPath` reads it as a folder with no row, and leaves it out of `updated_count`, `unchanged_count` and `unchanged` where it lies under the path refreshed;
- `updatePath` with a patch that only removes writes nothing to it and answers a null `registration`;
- `registerPath`, `applyPathBatch`, and `updatePath` with a patch that sets something make it a manual registration: the answer is a registration created, at the time of the request, with its first observation, and the stored totals stay (`analyzeInventory`).

An answer gives one trace of the automatic registrations it hides: how many, in `omitted_automatic_count` of `queryPaths` and `queryPathsGet` and `hidden_automatic_count` of `listEntries`, so that a client can ask for them.

Two answers serve an automatic registration's stored totals, which are what it is for: a usage report of the folder itself (`getUsage`) and its patterns (`getPathPatterns`) are answered from them, as for any registered path.
A usage report still counts its registered paths, its unregistered and described objects and its tags by the manual registrations alone: an automatic registration's objects are those of the nearest manual registration above it.

`removeStorage` removes every registration of the storage, automatic or not.
A relink of a manual registration drops the automatic registrations under it and at or under its target, and a later `analyzeInventory` registers again those its rules keep.
`unregisterPath` removes an automatic registration as it removes a manual one with no description, tag or attribute, and a later `analyzeInventory` may register the folder again.
`analyzeInventory` removes those its rules no longer keep, and leaves the others while a rule is off (`register_min_objects` null, `register_parents` false).

The summary and the groups of `queryPaths` count the registrations the filter matches.
A registered path the filter does not match, manual or automatic, adds its own objects to the nearest path above it that the filter matches, unless one of the filter's tag conditions fails on it, and nothing when no path above it matches ([*Count everything inside a match once*](schemas/PathGroup.md#count-everything-inside-a-match-once)).
An automatic registration carries no tag of its own and no attribute, and adds its objects under the tags it inherits.
A filter that hides automatic registrations counts each one's objects as they counted before it was registered: where the nearest manual registration above it in the scope counts them, and nowhere when none above it is in the scope.
So registering a folder automatically changes no figure of such a filter.
A filter that lists them takes each as a registered path: it adds its own objects, unless a manual registration above it is in the scope, where it adds them as that one does, and the filter matches it as a path that is not matched, but for how it was registered.
Each group counts by its own members: with `group_unfiltered_keys`, a group that holds an automatic registration the summary does not gives it its objects, and the summary gives them to the path above it.
`total`, and the `path_count` of the summary and of each group value, count the listed paths alone.
The counts of paths whose figures are unknown, truncated or not priced count a path that adds and is not listed only where its own totals are such: a path of a Bucket that adds whole figures counts in no count of the paths of a value it is not listed in.
An automatic registration that a filter hides counts in none of these counts, nor in `unobserved_count`, `without_stored_totals_count` or `totals_in_ancestor_count`: it adds the own objects the stored totals give it, and nothing where they give none.
No automatic registration counts in `unobserved_count`: the analysis that made it read what the inventory holds there.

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
| `reserve…` and `upload…` | The record does not change. A client gets a place for a listing's files, and puts them there. |
| `commit…` | Varve records what is at such a place, or at a location it may read (an inventory), and then checks it. |
| `check…` | The record does not change. Varve says whether a storage can be read, or whether marked Filesystems are in place. |
| `analyze…` | Varve counts an inventory and keeps its totals beside it. |
| `begin…` and `complete…` | The two halves of an action whose reading the client does. The first records nothing. |
| `relink…` | Varve moves a path's record to another path of its storage and touches nothing in it. |

No `operationId` says `create` or `delete` of a thing in storage, because no operation creates or deletes one.
