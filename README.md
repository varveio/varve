# Varve

**du for S3, GCS, Azure, and local disks, with prefix costs and tag rollups. Read-only, one Go binary.**

Check sizes live on a folder or bucket. Save the listing as an inventory, tag the folders you know, and explore it offline.
It only looks; nothing changes.

[Install Varve](#install), then try the two commands below with a folder on your disk.
For a walkthrough, see [First time here](docs/guide/README.md#first-time-here) or the [hosted docs](https://varve.io/docs).

| Start here | Run in order |
| --- | --- |
| Inspect a folder live, without cloud access or an inventory | `varve storage add ./code` <br> `varve du ./code -d 1` |
| [Try the public S3 demo](#try-it-on-a-public-bucket). The bucket owner pays for the LIST requests. | `varve storage add s3://1000genomes --s3-region us-east-1 --anonymous` <br> `varve inventory create 1000genomes` <br> `varve du 1000genomes: -d 1 --sort cost` |
| [Open one folder in the browser](docs/guide/open-the-browser.md). Adding it measures only that folder. | `varve storage add ./code` <br> `varve ui` |

## Your own disk

Add a folder such as `~/code` to record its filesystem as `home`. With live listing on
and no inventory in use, `du` walks just that folder. Here it contains three projects.

<!-- example: seed=empty disk=~/code -->
```console
$ varve storage add ~/code --slug home
Added Filesystem home
…
Registered home:code (6 files, … on disk)

$ varve du ~/code -d 1
Listed live at … UTC
PATH       FILES   ON DISK
home:code      6         …
axios          2         …
chalk          2         …
express        2         …
```

## Try it on a public bucket

Save an inventory for fast repeat reads offline, estimated costs per prefix, and totals by the owner tags you set.
The [1000 Genomes](https://registry.opendata.aws/1000-genomes/) bucket on S3 is public, so you can try this without
credentials ([install](#install) Varve first to run along). `storage add` gives
the bucket the short name `1000genomes`; a trailing colon (`1000genomes:`)
refers to the bucket root rather than a local folder. Listing all 477,714
objects took 5.1 s on a 16-vCPU Arm VM; `du` reads that saved listing offline.

<!-- The output shown is from the real bucket, read on 2026-12-03 in a terminal 100 columns wide; TestExamples runs these commands against a stand-in for it. -->
<!-- example: continue bucket=1000genomes -->
```console
$ varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
Added Bucket 1000genomes
…
```

When a new listing goes into use, Varve defaults to keeping it and the one it replaces.
It deletes the other ended whole-bucket listings it made. To keep every listing, run
`varve storage edit 1000genomes --inventory-retention all` before creating one.

<!-- example: continue real-run -->
```console
$ varve inventory create 1000genomes
inv_dc8imb8t7bg2btqjtgkg completed (477,714 files, 696.8 TiB), in use
…
```

<!-- example: continue -->
```console
$ varve du 1000genomes: -d 1 --sort cost
Inventory as of 2026-12-03 08:41 UTC · 0s ago
PATH                          FILES       SIZE  COST/MO
1000genomes:                477,714  696.8 TiB  $16,411
technical/                  118,663  242.1 TiB   $5,701
phase3/                     280,114  235.6 TiB   $5,549
phase1/                      21,748   89.1 TiB   $2,098
data/                         8,084   63.3 TiB   $1,491
1000G_2504_high_coverage/     6,659   49.3 TiB   $1,161
…

note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

You don't pay once for data you keep. You pay for it every month.
The bucket total includes 19 objects directly at the root as well as the 477,695 under prefixes.

The $16,411 monthly estimate uses the first list-price tier for every byte.
Tiered S3 pricing would be lower at this size. The estimate leaves out
requests, retrieval, egress, and discounts
([what a cost figure means](docs/concepts/cost-estimates.md)).

![varve du 1000genomes: adaptive prefix tree with sizes, share bars, newest dates, monthly cost estimates, and registered paths for the 697 TiB public 1000 Genomes bucket](docs/guide/images/du-1000genomes.png)

*After one `inventory create`, `varve du 1000genomes:` draws the 697 TiB bucket
offline with monthly cost estimates and registered paths.*

### Describe and tag any prefix

The best time to label data was the day it was created. The second best is today: you're already looking at it.
A listing alone leaves questions open. What is this? Who created it? Do we still need it?

Give `phase3/` a free-text description and an inheritable `owner` tag in your local record.
Then total the bucket by that tag.

<!-- The output shown is from the real bucket, read on 2026-12-03; TestExamples runs these commands against a stand-in for it. -->
<!-- example: continue -->
```console
$ varve edit 1000genomes:phase3/ --description "Phase 3 of the 1000 Genomes Project"
Registered 1000genomes:phase3/ (280,114 files, 235.6 TiB, from inventory inv_dc8imb8t7bg2btqjtgkg of 2026-12-03 08:41 UTC)
…

$ varve tag 1000genomes:phase3/ owner=me
Updated 1000genomes:phase3/
…

$ varve find 1000genomes: --group-by owner
Inventory as of 2026-12-03 08:41 UTC · 0s ago
KEY    VALUE  PATHS    FILES       SIZE  COST/MO
owner  —          1  197,600  461.2 TiB  $10,862
owner  me         1  280,114  235.6 TiB   $5,549

note: 2 rows
note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

Tags inherit down the tree unless a nested prefix overrides the same key. Every
object is counted once, so the rows sum cleanly to the bucket total ($5,549 +
$10,862 = $16,411). The `—` row shows that 461.2 TiB has no owner tag
([how grouped figures assign ownership](docs/internals/grouped-figures.md)).

Descriptions and tags live in your local record, keyed by path, searchable with
`varve search`, and untouched when you re-list. You or your scripts supply them;
Varve does not guess them. For a worked review of a private bucket, see
[Inventory your storage](docs/guide/inventory-your-storage.md).

### What a listing costs

Queries against this saved inventory send no requests to S3. This anonymous demo
needs no AWS account. Its 1,039 LIST requests would cost about half a cent at
the US East (N. Virginia) list price. Once saved,
you can explore the local listing and find registered paths offline
([what a listing costs](docs/concepts/inventories.md#what-a-listing-costs)). For your
own private buckets on AWS, GCS, Azure, or S3-compatible stores, see
[Add a bucket](docs/guide/add-a-bucket.md).

## Find patterns in file names

Back on the `home` disk, `summary` groups file names that follow a pattern. Here one layout
accounts for all 30 session logs. The day in the folder name
(`{A=01..30}`) appears again in the file name (`{=A}`).

<!-- example: continue bucket-away disk=~/.codex/sessions -->
```console
$ varve summary ~/.codex/sessions
Listed live at … UTC
home:.codex/sessions  30 files · … on disk
  1 layout holds 30 files (100%) · … (100%) · from 30 sampled names
      FILES     ON DISK  LAYOUT
         30           …  2026/05/{A=01..30}/rollout-2026-05-{=A}T09-14-13-{id}.jsonl
  Outside the layout: 0 files · 0 B
  e.g. 2026/05/01/rollout-2026-05-01T09-14-13-019e4ef6-bbfa-7340-aad5-000000000001.jsonl
```

Templates describe the names that were sampled; they are not selection globs
([how layouts are chosen](docs/internals/file-patterns.md)).

## Group sizes by tag

Tags inherit down the tree and child tags override parent ones, so you can tag a
root once and let standard shell tools override specific folders underneath.
For totals that count each file once across tags, take an inventory first.
It saves names and sizes from the whole disk and can take minutes.
[What a whole-disk listing changes](docs/guide/list-a-storage.md).

By default, Varve keeps the new listing and the one it replaces. It deletes
the other ended whole-disk listings it made. To keep every listing, run
`varve storage edit home --inventory-retention all` before creating one.

Here `~/code` is tagged `kind=source`, then `find` overrides the outermost
`node_modules` directories with `kind=node_modules`:

<!-- example: continue disk=~/code -->
```console
$ varve inventory create home
inv_dc8impltlhtb7tcjsvag completed (… files, … on disk), in use
…

$ varve tag ~/code kind=source
Updated home:code
…

$ find ~/code -type d -name node_modules -prune -exec varve tag {} kind=node_modules \;
Registered home:code/…/node_modules (1 file, … on disk, from inventory inv_dc8impltlhtb7tcjsvag of 2026-12-03 08:42 UTC)
…

$ varve find ~/code --group-by kind
Inventory as of 2026-12-03 08:42 UTC · 0s ago
KEY   VALUE         PATHS  FILES      SIZE
kind  node_modules      3      3  28.0 KiB
kind  source            1      3  14.0 KiB

note: 2 rows
```

The nested `node_modules` tags override `kind=source` for those directories, so
each file is counted once. Here 28 KiB belongs to `node_modules` and 14 KiB
to `source`. The groups show file sizes. The `du` table for `~/code` shows space
on disk, which depends on the filesystem. You can also
populate tags from other tools, such as each checkout's Git remote:
[Set tags from another tool](docs/guide/tag-from-another-tool.md).

## Open the record in a browser, or serve it

Run `varve ui` to browse your local record in a browser. You can also run Varve
as a server and connect from another terminal or a dev container; when pointed
at a server, writes go to the server's record
([The server](docs/concepts/server.md)).

<img src="docs/guide/images/ui-overview-1000genomes.png" width="836" alt="Varve's 1000 Genomes bucket Overview in Cost mode, with a ranked Folders table and cost totals by project, kind, and team.">

*Folders in the public 1000 Genomes bucket are ranked by estimated monthly cost, with descriptions and tag totals beside them. We added the descriptions and tags in our local record.*

## Install

Download the archive for your platform from [the release](https://github.com/varveio/varve/releases).
Check it against `SHA256SUMS` and put `varve` on your `PATH`.
[Install Varve](docs/guide/install.md) has the steps for Linux, macOS, and Windows on amd64 and arm64.
See [tested platforms](docs/guide/known-limits.md#windows-arm64-lacks-a-native-ci-run)
or [build from source](CONTRIBUTING.md#build).

`go install github.com/varveio/varve/cmd/varve@latest` installs the CLI without
the browser UI or commit stamp. For both, use a release archive or `make build`.

## Beside what you already use

- **`du`, `ncdu`, `s5cmd du`, `rclone ncdu`:** Fast ways to inspect a tree right
  now, and `ncdu -o` can save a local export to revisit later. Varve uses one
  workflow across local disks and S3/GCS/Azure buckets, adds monthly storage
  cost estimates per prefix, and keeps descriptions and inheritable tags that
  survive re-listing.
- [Amazon S3 Inventory](https://docs.aws.amazon.com/AmazonS3/latest/userguide/storage-inventory.html) delivers scheduled object reports. Varve lists a bucket on demand and saves the metadata on your machine as Parquet.
- **Provider dashboards and prefix cost reports:** Show storage usage and cost
  within one cloud provider, often with extra setup or depth limits. Varve reads names and metadata across
  providers and local disks. It groups sizes and costs by the tags
  you set at any depth.
- **Native bucket and object tags:** Mutate the storage itself and do not
  inherit across prefixes. Varve keeps tags in your local record, touches
  nothing in storage, and propagates tags down the tree.
- **Spreadsheets and wikis:** Separate ownership notes from live sizes and
  costs. Varve keeps both in one record, updated on every re-listing.

## How it works

- **Built for large buckets.** Listing is powered by
  [Swath](https://github.com/varveio/swath), which splits key ranges dynamically
  across parallel workers. Its [field guide](https://swath.varve.io/field-guide/)
  follows a run that listed 37M NOAA objects in 60.9 s on a 4-vCPU cloud VM.
  Swath listed 1.09B objects in 238 s on a 64-vCPU GCP `n4-highcpu-64` VM
  in the [`sentinel-cogs` run](https://github.com/varveio/swath/blob/v0.5.0-rc.4/docs/measurements/listing-runs.md#sentinel-cogs-2026-11-17).
- **Direct prefix reads over plain Parquet.** Listings use the draft
  [SeekParquet](https://github.com/varveio/seekparquet) profile we built to store
  only names and metadata in sorted, key-disjoint Parquet parts. Varve uses
  exact key bounds in a manifest to skip unrelated parts and Parquet page
  indexes to narrow reads. Whole-bucket queries still read the whole listing.
  Counting objects skips size values, and summing bytes reads only the relevant
  size pages. Varve queries the files directly without a database import.
  DuckDB or pyarrow can read the same files.
  [How readers select and check a listing](docs/internals/inventory-selection.md).
- **Record + inventory.** The record tracks registered paths, descriptions, and
  tags. An inventory saves a listing for repeated or offline reads. On a local
  disk or [supported bucket](docs/guide/see-sizes.md#buckets-you-can-read-live) with live listing on, you can also read sizes directly
  ([the record and the inventory](docs/internals/model.md)).
- **Notes stay separate from measurements.** Refreshing an inventory updates
  sizes and costs without ever modifying a description or tag.
- **One typed API.** The CLI, browser UI, and server all talk through the same
  contract ([`api/v1/`](api/v1/)).
- **Tested examples.** `TestExamples` runs the marked CLI examples in this
  README and the user guide. A stand-in serves the public bucket example.
  For a provider read marked `real-run`, the test compares output forms
  ([how Varve is tested](docs/internals/testing.md)).

By default, your local record and the listings Varve makes live in `~/.varveio`
([back up](docs/guide/backup.md) · [restore](docs/guide/restore.md) ·
[known limits](docs/guide/known-limits.md) ·
[internals](docs/internals/README.md)).

## Why Varve?

"What is this data, whose is it, and can we delete it?" should be a lookup, not an archaeology project.

## Roadmap and Varve Cloud

Varve is Apache-2.0 and will stay open-source. We are building **Varve Cloud**
on the same data model and API for teams managing shared storage. Planned
features include:

- **Multi-account history:** Connect cloud accounts, identify meaningful prefixes
  automatically, and track growth across inventories over time.
- **Access visibility and tag-scoped access:** Roll up access logs by prefix
  to see who reads what (and what is untouched), and scope least-privilege
  access for teams and agents by prefix tags rather than whole buckets.
- **Tag-driven lifecycle plans:** Write retention and tiering rules against
  prefix tags, with simulation and owner approval before anything changes.

Dealing with a messy storage estate or want to compare notes? Email
[hello@varve.io](mailto:hello@varve.io).

## Release status

Varve 0.1 is the first release. Stable commands keep their behavior across patch
releases. In 0.1, `du`, `find --group-by`, and `summary` are experimental, so
their flags and output may change between releases.

Read the [user guide](docs/guide/README.md) or
[report a problem](https://github.com/varveio/varve/issues). For security
reports, see [SECURITY.md](SECURITY.md); for conduct, the
[Code of Conduct](CODE_OF_CONDUCT.md). Licensed under
[Apache-2.0](LICENSE).
