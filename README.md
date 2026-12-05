# Varve

**du for S3, GCS, Azure, and local disks, with prefix costs and tag rollups. Read-only, one Go binary.**

Check sizes live, or save an inventory: a dated listing of a whole disk or bucket, kept on your machine. Explore it offline, see what each bucket prefix costs per month, and record who owns what.
Varve never modifies your storage or reads file contents.

![varve du 1000genomes: adaptive prefix tree with sizes, share bars, newest dates, monthly cost estimates, and registered paths for the 697 TiB public 1000 Genomes bucket](docs/guide/images/du-1000genomes.png)

*`varve du 1000genomes:` reads a saved inventory of the 697 TiB public 1000 Genomes bucket offline,
showing monthly cost estimates and registered paths. [Try it on a public bucket](#try-it-on-a-public-bucket).*

## Install

Download the archive for your platform from [the release](https://github.com/varveio/varve/releases).
Check it against `SHA256SUMS` and put `varve` on your `PATH`.
[Install Varve](docs/guide/install.md) has the steps for Linux, macOS, and Windows on amd64 and arm64.

`go install github.com/varveio/varve/cmd/varve@latest` installs the CLI without the browser UI or commit stamp.

## Your own disk

Replace `./code` with a folder on your disk. Here `home` names the disk. `du` walks that folder live.

<!-- example: seed=disk -->
```console
$ varve storage add ./code --slug home
Added Filesystem home
…
Registered home:code (6 files, … on disk)

$ varve du ./code -d 1 -o wide
Listed live at … UTC
PATH       FILES   ON DISK      SIZE  COVERAGE  UNPRICED
home:code      6         …  42.0 KiB  full
axios          2         …  24.0 KiB  full
chalk          2         …  12.0 KiB  full
express        2         …   6.0 KiB  full
```

`SIZE` totals the file lengths. `ON DISK` measures the space the folder occupies on your filesystem.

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

Creating an inventory can [delete older local listings](docs/guide/list-a-storage.md#2-start-the-listing-and-wait).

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

The $16,411 monthly estimate uses the first list-price tier for every byte. [What a cost figure means](docs/concepts/cost-estimates.md).

Tag the `phase3/` prefix in your local record, then group the bucket by `owner`.

<!-- example: continue bucket-away -->
```console
$ varve tag 1000genomes:phase3/ owner=me
Registered 1000genomes:phase3/ (280,114 files, 235.6 TiB, from inventory inv_dc8imb8t7bg2btqjtgkg of 2026-12-03 08:41 UTC)
…

$ varve find 1000genomes: --group-by owner
Inventory as of 2026-12-03 08:41 UTC · 0s ago
KEY    VALUE  PATHS    FILES       SIZE  COST/MO
owner  —          1  197,600  461.2 TiB  $10,862
owner  me         1  280,114  235.6 TiB   $5,549

note: 2 rows
note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

The `—` row accounts for 461.2 TiB with no `owner` tag. Tags apply below a prefix unless a nested prefix overrides the same key. Each object counts once.

## Browser UI

<img src="docs/guide/images/ui-overview-1000genomes.png" width="836" alt="Varve's 1000 Genomes bucket Overview in Cost mode, with a ranked Folders table and cost totals by project, kind, and team.">

*The browser ranks prefixes by estimated monthly cost and shows the descriptions and tags you add to your record.*

## What else it does

- [Find patterns in file names](docs/guide/browse-a-folder.md#find-patterns-in-file-names)
- [Group sizes by tag on your own disk](docs/guide/total-by-owner.md#group-sizes-by-tag-on-your-own-disk)
- [Inventory your storage](docs/guide/inventory-your-storage.md)
- [Serve the record](docs/guide/serve-a-record.md)
- [Permissions for your own buckets](docs/guide/add-a-bucket.md#before-you-begin)
- [What a listing costs](docs/concepts/inventories.md#what-a-listing-costs)

## Beside what you already use

- `du`, `ncdu`, `s5cmd du` and `rclone ncdu` show sizes. Varve adds prefix cost estimates and keeps descriptions and tags across listings.
- [Amazon S3 Inventory](https://docs.aws.amazon.com/AmazonS3/latest/userguide/storage-inventory.html) delivers scheduled reports. Varve lists on demand and saves Parquet files on your machine.
- Provider dashboards show usage and costs within one cloud. Varve groups sizes by tag across disks and buckets, with cost estimates for buckets.
- Native object tags live on the objects. Varve stores tags in your record and applies them down the tree.
- Spreadsheets and wikis keep ownership notes. Varve keeps those notes alongside sizes and costs from your latest inventory.

## How it works

The record holds registered paths, descriptions and tags. An inventory saves names and metadata as local Parquet files that Varve reads directly by prefix.
[Swath](https://github.com/varveio/swath) lists buckets in parallel. It listed [37M NOAA objects in 60.9 s on a 4-vCPU cloud VM](https://swath.varve.io/field-guide/) and [1.09B objects in 238 s on a 64-vCPU GCP `n4-highcpu-64` VM](https://github.com/varveio/swath/blob/v0.5.0-rc.4/docs/measurements/listing-runs.md#sentinel-cogs-2026-11-17).

[The record and the inventory](docs/internals/model.md) · [How readers select a listing](docs/internals/inventory-selection.md).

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
