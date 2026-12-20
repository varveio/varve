# Varve

**Storage inventory and metadata record for S3, GCS, Azure, and filesystems. Read-only, one Go binary.**

Varve can read a folder or bucket prefix live, or save a listing as an inventory
(sorted Parquet files on your machine) so repeat queries run offline. You can see
folder sizes, estimated monthly storage cost per bucket prefix, and totals grouped
by any `key=value` tags you set (`owner`, `team`, `project`, `retention`, `kind`).
Attach free-text descriptions and inheritable tags to any path to record what it is
for and who owns it; they live in a separate local SQLite record and survive
re-listing. See everything untagged in its own row. `varve summary` collapses
repetitive file names into readable path patterns with counts and sizes, no regex
needed. Varve never modifies your buckets or files, and never reads file contents.

![varve du 1000genomes: adaptive prefix tree with sizes, share bars, newest dates, monthly cost estimates, and registered paths for the 697 TiB public 1000 Genomes bucket](docs/guide/images/du-1000genomes.png)

*After one `inventory create`, `varve du 1000genomes:` draws the 697 TiB bucket
offline with monthly cost estimates and registered paths.*

## Install

```bash
brew install varveio/tap/varve
```

Or install the latest Linux or macOS release with checksum verification (no `sudo`, installs to `~/.local/bin`):

```bash
curl -fsSL https://varve.io/install.sh | sh
```

The `varve` package on PyPI is unrelated. Do not install it with `pip`.

You can also download an archive directly from [the release](https://github.com/varveio/varve/releases),
check it against `SHA256SUMS` and put `varve` on your `PATH`.
[Install Varve](https://varve.io/docs/guide/install) covers Linux, macOS, and Windows (amd64 and arm64).
See [tested platforms](docs/guide/known-limits.md#windows-arm64-lacks-a-native-ci-run)
or [build from source](CONTRIBUTING.md#build).

Once installed, pick an example below (replace `./code` with an existing folder below its mount point), or read [First time here](docs/guide/README.md#first-time-here) and the [hosted docs](https://varve.io/docs).

| Start here | Run in order |
| --- | --- |
| Read a public bucket once, with sizes and estimated costs, no setup and nothing saved | `varve du s3://1000genomes/ --anonymous` |
| [Summarize recurring file-name patterns](docs/guide/summarize-file-patterns.md) on a public S3 prefix in one command | `varve summary s3://1000genomes/1000G_2504_high_coverage/ --anonymous` |
| Inspect a folder live, without cloud access or an inventory | `varve storage add ./code` <br> `varve du ./code -d 1` |
| [Save an inventory of that bucket](#try-it-on-a-public-bucket) for offline repeat queries and tag totals | `varve storage add s3://1000genomes --s3-region us-east-1 --anonymous` <br> `varve inventory create 1000genomes` <br> `varve du 1000genomes: -d 1 --sort cost` |
| [Open one folder in the browser](docs/guide/open-the-browser.md). Adding it measures only that folder. | `varve storage add ./code` <br> `varve ui` |

## Try it on a public bucket

The [1000 Genomes](https://registry.opendata.aws/1000-genomes/) bucket on S3 is public, so you can try this without
credentials ([install](#install) Varve first to run along). `storage add` gives
the bucket the short name `1000genomes`; a trailing colon (`1000genomes:`)
refers to the bucket root rather than a local folder. Listing all 477,714
objects took 5.1 s on a 16-vCPU Arm VM; `du` reads that saved listing offline.

<!-- The output shown is from the real bucket, read on 2026-12-03 in a terminal 100 columns wide; TestExamples runs these commands against a stand-in for it. -->
<!-- example: seed=empty bucket=1000genomes -->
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

The folder rows, including those omitted here, account for 477,695 files.
The bucket total includes 19 more objects directly at the root.

`COST/MO` estimates monthly storage for current objects at S3 list price,
excluding older versions, requests, egress, and discounts
([how costs are estimated](docs/concepts/cost-estimates.md)).

### Describe and tag any prefix

You can attach a free-text description and any `key=value` tags you want
(`owner`, `team`, `project`, `retention`, and so on) to any folder or bucket
prefix. Here `phase3/` gets a description and `owner=me` in your local record,
`inventory analyze` stores the bucket's figures for its registered paths, and
`find --group-by` totals the bucket by `owner` from them. Nothing is written to
the bucket.

<!-- The output shown is from the real bucket, read on 2026-12-03; TestExamples runs these commands against a stand-in for it. -->
<!-- example: continue -->
```console
$ varve edit 1000genomes:phase3/ --description "Phase 3 of the 1000 Genomes Project"
Registered 1000genomes:phase3/ (280,114 files, 235.6 TiB, from inventory inv_dc8imb8t7bg2btqjtgkg of 2026-12-03 08:41 UTC)
…

$ varve tag 1000genomes:phase3/ owner=me
Updated 1000genomes:phase3/
…

$ varve inventory analyze 1000genomes
Analyzed 477,714 objects into 2 registered paths of 1000genomes from inv_dc8imb8t7bg2btqjtgkg in …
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
$10,862 = $16,411). The `—` row holds the 197,600 objects with no `owner` tag
([how grouped figures assign ownership](docs/internals/grouped-figures.md)).

Descriptions and tags live in your local record, keyed by path, searchable with
`varve search`, and untouched when you re-list. You or your scripts supply them;
Varve does not guess them.

### Find path patterns

`summary` groups repetitive file names into path patterns and pairs companion suffixes
like `.cram` and `.cram.crai`. Here 6,659 files (49.3 TiB) under
`1000G_2504_high_coverage/` collapse into 9 patterns, leaving 35 files outside:

<!-- The output shown is from the real bucket, read on 2026-12-04; TestExamples runs this command against a stand-in for it. -->
<!-- example: continue -->
```console
$ varve summary 1000genomes:1000G_2504_high_coverage/
Inventory as of 2026-12-04 21:23 UTC · 1d ago
1000genomes:1000G_2504_high_coverage/  6,659 files · 49.3 TiB
  9 patterns hold 6,624 files (99%) · 49.2 TiB (>99%) · from 6,659 sampled names
      FILES        SIZE  PATTERN
      5,008    37.6 TiB  per suffix: data/ERR{3239276..3243163 · >256 values}/{HG,NA}{00096..21144 · >256 values}.final{.cram,.cram.crai}
                .cram 2,504 files · 37.6 TiB | .cram.crai 2,504 files · 3.2 GiB
                         e.g. data/ERR3239276/NA06985.final.cram
      1,396    10.1 TiB  per suffix: additional_698_related/data/ERR{3988761..3989458}/{HG,NA}{00405..20358 · >256 values}.final{.cram,.cram.crai}
                .cram 698 files · 10.1 TiB | .cram.crai 698 files · 916.5 MiB
         44     1.5 TiB  per suffix: working/20201028_3202_raw_GT_with_annot/20201028_CCDG_14151_B01_GRM_WGS_2020-08-05_chr{1..22}.recalibrated_variants.vcf{.gz,.gz.tbi}
                .gz 22 files · 1.5 TiB | .gz.tbi 22 files · 2.9 MiB
  + 6 smaller patterns · 176 files · 76.1 GiB · --all shows them
  Outside all 9 patterns: 35 files · 80.3 GiB
```

Patterns describe the names that were sampled; they are not selection globs
([Summarize file-name patterns](docs/guide/summarize-file-patterns.md),
[how patterns are chosen](docs/internals/file-patterns.md)).

### What a listing costs

Creating the inventory is the only step that talks to S3. This anonymous demo
needs no AWS account. Its 1,039 LIST requests would cost about half a cent at
the US East (N. Virginia) list price. Once saved,
you can explore the local listing and find registered paths offline
([what a listing costs](docs/concepts/inventories.md#what-a-listing-costs)). For your
own private buckets on AWS, GCS, Azure, or S3-compatible stores, see
[Add a bucket](docs/guide/add-a-bucket.md).

## Your own disk

The same commands work on filesystems (local disks, external drives, and mounted network shares). This small example uses three
project folders under `~/code`. Adding that folder under the name `home`
records its whole filesystem. With live listing on and no inventory in use,
`du` walks the folder you ask about and saves nothing.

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

For a local disk, `du` reports space on disk and omits cost. After a live read of two seconds
or more on a terminal, Varve also offers to take an inventory for faster repeat reads.

### Group sizes by tag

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
to `source`. The groups show file sizes. The `du` table above shows space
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

## Beside what you already use

- **`du`, `ncdu`, `s5cmd du`, `rclone ncdu`:** Fast ways to inspect a tree right
  now, and `ncdu -o` can save a local export to revisit later. Varve uses one
  workflow across filesystems and S3/GCS/Azure buckets, adds monthly storage
  cost estimates per prefix, and keeps descriptions and inheritable tags that
  survive re-listing.
- **Provider dashboards and prefix cost reports:** Show storage usage and cost
  within one cloud provider, often with extra setup or depth limits. Varve reads names and metadata across
  providers and filesystems. It groups sizes and costs by the owners or tags
  you define at any depth.
- **Native bucket and object tags:** Mutate the storage itself and do not
  inherit across prefixes. Varve keeps tags in your local record, touches
  nothing in storage, and propagates tags down the tree.
- **Spreadsheets and wikis:** Separate ownership notes from live sizes and
  costs. Varve keeps both in one record, updated on every re-listing.

## How it works

- **Built for large buckets.** Listing is powered by
  [Swath](https://github.com/varveio/swath), which splits key ranges dynamically
  across parallel workers. Its [field guide](https://varve.io/swath/field-guide/)
  follows a run that listed 37M NOAA objects in 60.9 s on a 4-vCPU cloud VM.
  Swath listed 1.09B objects in 238 s on a 64-vCPU GCP `n4-highcpu-64` VM
  in the [`sentinel-cogs` run](https://github.com/varveio/swath/blob/v0.5.0-rc.6/docs/measurements/listing-runs.md#sentinel-cogs-2026-11-17).
- **Direct prefix reads over plain Parquet.** Listings use the draft
  [SeekParquet](https://github.com/varveio/seekparquet) profile we built to store
  only names and metadata in sorted, key-disjoint Parquet parts. Varve uses
  exact key bounds in a manifest to skip unrelated parts and Parquet page
  indexes to narrow reads. Whole-bucket queries still read the whole listing.
  Counting objects skips size values, and summing bytes reads only the relevant
  size pages. Varve queries the files directly without a database import.
  DuckDB or pyarrow can read the same files.
  [How readers select and check a listing](docs/internals/inventory-selection.md).
- **Pattern summaries from names alone.** `varve summary` uses the same
  two-pass pattern-inference engine published standalone as
  [Pathshape](https://github.com/varveio/pathshape), a Go library and stdin CLI.
  Pass 1 samples up to 65,536 names (reserving up to 32 slots for the largest
  files) to learn frozen rules; Pass 2 recounts every file in the folder for
  exact counts and byte totals.
- **Read-only, offline, one Go binary.** Varve lists names and metadata
  without reading file contents or moving or deleting files. A locally saved
  listing works offline. Apache-2.0, no sign-up, no telemetry, everything stays on your
  machine (v0.1, tested in CI on Linux, macOS, and Windows amd64; released for
  amd64 and arm64).
- **Record + inventory.** The record tracks registered paths, descriptions, and
  tags. An inventory saves a listing for repeated or offline reads. On a
  filesystem or [supported bucket](docs/guide/see-sizes.md#buckets-you-can-read-live) with live listing on, you can also read sizes and estimated bucket costs directly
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

## Roadmap and Varve Cloud

Varve is Apache-2.0 and will stay open-source. We are building **Varve Cloud**
on the same data model and API for teams managing shared storage. Planned
features include:

- **Multi-account discovery and history:** Connect cloud accounts, discover
  meaningful prefixes automatically, and track growth across inventories over
  time.
- **Access visibility and tag-scoped access:** Roll up access logs by prefix
  to see who reads what (and what is untouched), and scope least-privilege
  access for teams and agents by prefix tags rather than whole buckets.
- **Tag-driven lifecycle plans:** Write retention and tiering rules against
  prefix tags, with simulation and owner approval before anything changes.

Dealing with a messy storage estate or want to compare notes? Email
[hello@varve.io](mailto:hello@varve.io).

## Release status

Varve is at 0.x. We try not to break existing commands, flags, fields and
output, but anything may change in a minor release, and the release notes name
what changed. A patch release fixes bugs and keeps them as they are.

Read the [docs](https://varve.io/docs) or
[report a problem](https://github.com/varveio/varve/issues). For security
reports, see [SECURITY.md](SECURITY.md); for conduct, the
[Code of Conduct](CODE_OF_CONDUCT.md). Licensed under
[Apache-2.0](LICENSE).
