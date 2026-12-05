# Varve

**du for S3, GCS, Azure, and local disks, with prefix costs and tag rollups. Read-only, one Go binary.**

Check sizes live, or save an inventory: a dated listing of a whole disk or bucket, kept on your machine, to explore offline with estimated monthly costs per bucket prefix.

Record what each folder or bucket prefix is for and who owns it, as free-text descriptions and inheritable tags. That record stays when you list again; sizes and estimated costs total by any tag, and untagged bytes get their own row.

Varve never modifies your storage or reads file contents.

![varve du 1000genomes: prefix tree with sizes, share bars, newest dates, estimated monthly costs, and registered paths for the 697 TiB public 1000 Genomes bucket](docs/guide/images/du-1000genomes.png)

*`varve du 1000genomes:` reads a saved inventory of the 697 TiB public 1000 Genomes bucket offline,
showing estimated monthly costs and registered paths. [Try it on a public bucket](#try-it-on-a-public-bucket) or [see `varve summary` turn 30 file names into one layout](#find-patterns-in-file-names).*

## Install

Download the archive for your platform from [the release](https://github.com/varveio/varve/releases).
Check it against `SHA256SUMS` and put `varve` on your `PATH`.
[Install Varve](docs/guide/install.md) has the steps for Linux, macOS, and Windows on amd64 and arm64.
We’ve tested Varve on Linux and macOS. Windows is the least tested. [Tested platforms](docs/guide/known-limits.md#windows-arm64-lacks-a-native-ci-run).

`go install github.com/varveio/varve/cmd/varve@latest` installs the CLI without the browser UI or commit stamp.
For both, use a release archive or [build from source with `make build`](CONTRIBUTING.md#build).

## Your own disk

Replace `./code` with a folder on your disk. The first command names its whole filesystem `home` and registers the folder.
With no inventory in use, `du` walks only the folder you ask about and saves nothing.

<!-- example: seed=disk -->
```console
$ varve storage add ./code --slug home
Added Filesystem home
…
Registered home:code (6 files, … on disk)

$ varve du ./code -d 1
Listed live at … UTC
PATH       FILES   ON DISK
home:code      6         …
axios          2         …
chalk          2         …
express        2         …
```

`PATH` names each folder, `FILES` counts the files below it, and `ON DISK` measures allocated space (44.0 KiB for `home:code` on our filesystem).

Run `varve ui` to [browse the folder you just added](docs/guide/open-the-browser.md).

## Try it on a public bucket

The public [1000 Genomes bucket](https://registry.opendata.aws/1000-genomes/) on S3 allows anonymous listing.
`storage add` names the bucket `1000genomes` in your local record. The trailing colon in `1000genomes:` addresses its root.

<!-- The output shown is from the real bucket, read on 2026-12-03 in a terminal 100 columns wide; TestExamples runs these commands against a stand-in for it. -->
<!-- example: continue bucket=1000genomes -->
```console
$ varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
Added Bucket 1000genomes
…
```

By default Varve keeps the new listing and the one it replaces, deleting the other whole-bucket listings it made that have ended. To keep them all, run `varve storage edit 1000genomes --inventory-retention all` first.

<!-- example: continue real-run -->
```console
$ varve inventory create 1000genomes
inv_dc8imb8t7bg2btqjtgkg completed (477,714 files, 696.8 TiB), in use
…
```

Listing all 477,714 objects took 5.1 s on a 16-vCPU Arm VM. `du` reads the local Parquet files offline.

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

Varve estimates $16,411 per month at the first list-price tier for every byte. Tiered S3 pricing would be lower. The estimate excludes requests, retrieval, egress, and discounts. [How Varve estimates storage costs](docs/concepts/cost-estimates.md).

### Describe and tag a prefix

What is this? Who owns it? Do we still need it? You or your scripts supply the descriptions and tags. Varve does not guess them.
Record a description and an `owner` tag on `phase3/`, then group the bucket by that tag.

<!-- example: continue bucket-away -->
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

The description belongs to `phase3/` alone. Its `owner` tag applies below it unless a nearer prefix sets the same key.
Each object counts once. The `—` row holds the 197,600 objects (461.2 TiB) with no `owner` tag.
The estimated monthly costs add up to the bucket total ($5,549 + $10,862 = $16,411). [How grouped figures assign ownership](docs/internals/grouped-figures.md).

Run `varve search "Phase 3"` to find the prefix again by its description, even after you replace the inventory.

## Find patterns in file names

`varve summary` groups repeated file names into layouts. Here the day in the folder name (`{A=01..30}`) repeats in the file name (`{=A}`).

<!-- example: continue disk=~/.codex/sessions -->
```console
$ varve summary ~/.codex/sessions
Listed live at … UTC
home:.codex/sessions  30 files · … on disk
  1 layout holds 30 files (100%) · … (100%) · from 30 sampled names
      FILES     ON DISK  LAYOUT
         30           …  2026/05/{A=01..30}/rollout-2026-05-{=A}T09-14-13-{id}.jsonl
…
```

## Browser UI

<img src="docs/guide/images/ui-overview-1000genomes.png" width="836" alt="1000 Genomes prefixes ranked by estimated monthly cost, with estimates grouped by project, kind, and team.">

*We added the descriptions and tags shown here to our local record. The browser ranks the prefixes by estimated monthly cost.*

## What else it does

- [Read a file name layout](docs/guide/browse-a-folder.md#find-patterns-in-file-names)
- [Group sizes by tag on your own disk](docs/guide/total-by-owner.md#group-sizes-by-tag-on-your-own-disk)
- [Inventory your storage](docs/guide/inventory-your-storage.md)
- [Serve the record](docs/guide/serve-a-record.md) so connected clients write to the server’s record.
- [Permissions for your own buckets](docs/guide/add-a-bucket.md#before-you-begin)
- [What a listing costs](docs/concepts/inventories.md#what-a-listing-costs)

## Beside what you already use

- `du`, `ncdu`, `s5cmd du` and `rclone ncdu` show sizes. `ncdu -o` can save a local export. Varve uses the same commands on disks and S3, GCS, and Azure buckets, with descriptions and tags that survive a new listing.
- [Amazon S3 Inventory](https://docs.aws.amazon.com/AmazonS3/latest/userguide/storage-inventory.html) delivers scheduled reports. Varve lists on demand and saves Parquet files on your machine.
- Provider dashboards report usage within one cloud. Varve totals sizes and estimated monthly bucket costs by tags you set at any depth.
- Setting a native bucket or object tag changes metadata on the storage itself. Those tags don’t inherit across prefixes. Varve writes tags to your record, where they apply down the tree.
- Spreadsheets and wikis hold ownership notes. Varve shows those notes alongside sizes and estimated costs from your latest inventory.

## How it works

Swath splits key ranges dynamically across parallel workers as it lists a bucket.
It listed 37M NOAA objects in 60.9 s on a 4-vCPU cloud VM and 1.09B objects in `sentinel-cogs` in 238 s on a 64-vCPU GCP `n4-highcpu-64` VM.
[Swath](https://github.com/varveio/swath) · [NOAA run](https://swath.varve.io/field-guide/) · [`sentinel-cogs` run](https://github.com/varveio/swath/blob/v0.5.0-rc.4/docs/measurements/listing-runs.md#sentinel-cogs-2026-11-17).

An inventory stores names and metadata in sorted Parquet parts with non-overlapping key ranges, using the SeekParquet profile.
For a prefix query, Varve uses exact key bounds in the manifest to skip unrelated parts and Parquet page indexes to narrow the read.
Counting objects skips size values. Summing bytes reads only the relevant size pages. A whole-bucket query still reads the whole listing.
Varve reads the files directly without a database import. DuckDB and pyarrow can read the same files.
[SeekParquet](https://github.com/varveio/seekparquet) · [How readers select a listing](docs/internals/inventory-selection.md).

By default the record and the listings Varve creates live in `~/.varveio`. You don’t need a Varve account. The CLI has no background daemon, update checks, or telemetry.
[The record and the inventory](docs/internals/model.md) · [Back up](docs/guide/backup.md) · [Restore](docs/guide/restore.md) · [Known limits](docs/guide/known-limits.md).

The CLI, browser UI, and server share [one typed API](api/v1/).
`TestExamples` runs the marked examples in this README and the guides against the built CLI, using a local stand-in for the public bucket. [How Varve is tested](docs/internals/testing.md).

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

Varve 0.1 is the first release. Stable commands keep their behavior across patch releases.
`du`, `find --group-by` and `summary` are experimental. Their flags and output may change between releases.

[Hosted docs](https://varve.io/docs) · [User guide](docs/guide/README.md) · [Report a problem](https://github.com/varveio/varve/issues) · [Security](SECURITY.md) · [Code of Conduct](CODE_OF_CONDUCT.md) · [License](LICENSE).
