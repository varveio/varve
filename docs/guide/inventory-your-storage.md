# Inventory your storage

Save a dated listing of a Bucket, then use the record to track what each prefix holds and which prefixes you have reviewed.

## Before you begin

Choose a Bucket you have permission to list and use its short name wherever you see `example-archive`.
The example uses a hypothetical private archive with two prefixes, `reports/` and `exports/`.

Have `jq` ready for the coverage check. If your Bucket is new to the record, [add the Bucket](add-a-bucket.md).

The UK NCSC describes one part of migration planning as “forming a record of the data you hold (including its expected lifetime and its value to an adversary)”.
See the [NCSC migration guidance](https://www.ncsc.gov.uk/guidance/pqc-migration-timelines).

## 1. Save the listing and check its coverage

Listing saves object names and metadata on your machine. You pay for LIST requests on your Bucket. A large listing can take minutes.

Readers of the record will see the new listing. By default Varve keeps it and its predecessor and silently deletes older whole-bucket listings it made.

<!-- example: seed=empty bucket=example-archive -->
```console
$ listing=$(varve inventory create example-archive -o json) && \
  printf '%s\n' "$listing" | jq -ec '.inventory | select(.in_use) | .result | {coverage, file_count, size_bytes}'
{"coverage":"full","file_count":3,"size_bytes":3298534883328}
```

`full` means the listing reached all entries in scope. With `truncated`, treat the size as a lower bound.

## 2. Compare monthly cost by prefix

Read the saved inventory and sort the prefixes by estimated monthly storage cost.

<!-- example: continue -->
```console
$ varve du example-archive: -d 1 --sort cost
Inventory as of 2026-12-05 09:00 UTC · 0s ago
PATH              FILES     SIZE  COST/MO
example-archive:      3  3.0 TiB      $71
reports/              2  2.0 TiB      $47
exports/              1  1.0 TiB      $24
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

## 3. Record what you know about a prefix

Ask the team responsible for `reports/` who owns it, what it is for, how long to keep it and how long it must stay confidential.
Write their answers as tags in the record. These example dates represent two separate decisions.

<!-- example: continue -->
```sh
varve tag example-archive:reports/ owner=finance purpose=annual-reporting keep-until=2033-06-30 confidential-until=2030-06-30
```

## 4. Total the bytes by owner tag

Group the same listing by the owner tags you set.

<!-- example: continue -->
```console
$ varve find example-archive: --group-by owner
Inventory as of 2026-12-05 09:00 UTC · 0s ago
KEY    VALUE    PATHS  FILES     SIZE  COST/MO
owner  finance      1      2  2.0 TiB      $47
owner  —            1      1  1.0 TiB      $24
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

The `—` row shows that 1.0 TiB has no owner tag. Ask about `exports/` next.

## 5. Track the review

Mark `reports/` once you have reviewed it. After migration, change its tag to `status=migrated`. On a prefix due for earlier removal, you could record `delete-by=2027-06-30`.

<!-- example: continue -->
```sh
varve tag example-archive:reports/ status=reviewed
```

## Check it worked

Total by `status` to see what is left. Here 2.0 TiB is marked reviewed and 1.0 TiB still has no status tag.

<!-- example: continue -->
```console
$ varve find example-archive: --group-by status
Inventory as of 2026-12-05 09:00 UTC · 0s ago
KEY     VALUE     PATHS  FILES     SIZE  COST/MO
status  reviewed      1      2  2.0 TiB      $47
status  —             1      1  1.0 TiB      $24
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

### What this is not

Varve lists names and metadata. It does not read file contents, classify data or detect sensitive data.

It knows nothing about encryption, keys or algorithms. Varve does not find owners. You record them and their handling decisions.

## Next

Start with one bucket you've been afraid to touch. It only looks; nothing changes.
[Tag a path](tag-a-path.md).
