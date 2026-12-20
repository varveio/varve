# Varve

**Storage inventory and metadata record for S3, GCS, Azure, and filesystems. Read-only, one Go binary.**

[Install](#install) · [Live 59 TiB demo](https://demo.varve.io/nf-core) · [Interactive 697 TiB essay](https://preview-pattern-cinema.varve-io.pages.dev/preview/xray/essay/) · [Docs](https://varve.io/docs)

- **See what's there.** Folder sizes, estimated monthly bucket costs, and inferred file-name patterns across S3, GCS, Azure, and filesystems — live or offline, no regex needed.
- **Record what you know.** Attach descriptions and inheritable `key=value` tags to any path in a local SQLite record that survives every re-listing, with untagged storage totaled in its own row.
- **Built for scale.** Parallel bucket listing (1.09B S3 objects in 238 s) saved as plain sorted Parquet you can query offline with Varve, DuckDB, or pyarrow.

<!-- The output shown is from the real bucket, read on 2026-12-20; TestExamples runs this command against a stand-in for it. -->
<!-- example: seed=empty bucket=1000genomes real-run -->
```console
$ varve summary s3://1000genomes/1000G_2504_high_coverage/ --anonymous
Listed live at …
s3://1000genomes/1000G_2504_high_coverage/  6,659 files · 49.3 TiB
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
…
```

*One anonymous command collapses 6,659 files (49.3 TiB) in the public 1000 Genomes bucket into 9 patterns and pairs companion suffixes like `.cram` with `.cram.crai` ([Summarize file-name patterns](docs/guide/summarize-file-patterns.md)). Varve reads names and metadata only — never file contents, and never modifies your buckets or files.*

## Install

**Homebrew (macOS and Linux)**

```bash
brew install varveio/tap/varve
```

**Linux and macOS (checksum-verified, no `sudo`, installs to `~/.local/bin`)**

```bash
curl -fsSL https://varve.io/install.sh | sh
```

[Release archives & `SHA256SUMS`](https://github.com/varveio/varve/releases) · [Install guide (Linux, macOS, Windows)](https://varve.io/docs/guide/install) · [Build from source](CONTRIBUTING.md#build). The `varve` package on PyPI is unrelated — do not install it with `pip`.

## Try it on a public bucket

The [1000 Genomes](https://registry.opendata.aws/1000-genomes/) S3 bucket is public and needs no AWS credentials. Save one listing (477,714 objects; 5.1 s on a 16-vCPU Arm VM; 1,039 LIST requests, about half a cent at list price), then run `du`, `summary`, and tag rollups offline:

<!-- The output shown is from the real bucket, read on 2026-12-03 in a terminal 100 columns wide; TestExamples runs these commands against a stand-in for it. -->
<!-- example: seed=empty bucket=1000genomes -->
```console
$ varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
Added Bucket 1000genomes
…
```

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

![varve du 1000genomes: adaptive prefix tree with sizes, share bars, newest dates, monthly cost estimates, and registered paths for the 697 TiB public 1000 Genomes bucket](docs/guide/images/du-1000genomes.png)

*`COST/MO` estimates monthly storage for current objects at S3 list price ([how costs are estimated](docs/concepts/cost-estimates.md)). See [Add a bucket](docs/guide/add-a-bucket.md) for your own AWS, GCS, Azure, or S3-compatible buckets.*

### Record what you know and group by owner

A listing shows that `phase3/` holds 235.6 TiB, not who owns it or why it exists. Attach a description and `owner` tag in your local record, analyze stored figures, and total the whole bucket by owner — nothing is written to S3:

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

Tags inherit down the tree unless a nested path overrides the same key, and every object counts once ($5,549 + $10,862 = $16,411). The `—` row totals the 197,600 untagged objects. Descriptions and tags stay in your local SQLite record across every re-listing ([grouped figures](docs/internals/grouped-figures.md) · [tag from another tool](docs/guide/tag-from-another-tool.md)).

## Your own disk

The same commands work on local disks, external drives, and mounted network shares. With no inventory saved, `du` and `summary` walk the folder live and report space on disk:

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

See [Add a disk](docs/guide/add-a-disk.md), [List a storage](docs/guide/list-a-storage.md), and [Summarize file-name patterns](docs/guide/summarize-file-patterns.md#3-summarize-a-local-folder).

## Open the record in a browser, or serve it

Run `varve ui` to explore your local record in a browser, or inspect the hosted [59 TiB live demo](https://demo.varve.io/nf-core) (or point any `varve` CLI at it with `VARVE_ENDPOINT=https://demo.varve.io/nf-core`). See [The server](docs/concepts/server.md) for sharing one record across terminals or dev containers.

<img src="docs/guide/images/ui-overview-1000genomes.png" width="836" alt="Varve's 1000 Genomes bucket Overview in Cost mode, with a ranked Folders table and cost totals by project, kind, and team.">

## Beside what you already use

- **`du`, `ncdu`, `s5cmd du`, `rclone ncdu`:** Fast one-off tree inspection (and `ncdu -o` exports locally). Varve uses one workflow across filesystems and S3/GCS/Azure buckets, adds prefix cost estimates and file-name patterns, and keeps descriptions and inheritable tags across re-listings.
- **Provider dashboards and prefix cost reports:** Scoped to one cloud provider, often with setup or depth limits. Varve works across providers and filesystems and groups sizes and costs by the tags you define at any depth.
- **Native bucket and object tags:** Mutate the storage itself and do not inherit across prefixes. Varve keeps tags in your local record without touching storage and propagates them down the tree.
- **Spreadsheets and wikis:** Drift from live sizes and costs. Varve keeps notes beside measurements that update on every re-listing.

## How it works

- **Parallel bucket listing:** Powered by [Swath](https://github.com/varveio/swath), which splits key ranges dynamically across workers — 37M NOAA objects in 60.9 s on 4 vCPUs ([field guide](https://varve.io/swath/field-guide/)) and 1.09B objects in 238 s on 64 vCPUs ([`sentinel-cogs` run](https://github.com/varveio/swath/blob/v0.5.0-rc.6/docs/measurements/listing-runs.md#sentinel-cogs-2026-11-17)).
- **Direct prefix reads over plain Parquet:** Listings use [SeekParquet](https://github.com/varveio/seekparquet) — sorted, key-disjoint Parquet parts with manifest bounds and page indexes, queried directly with no database import and readable by DuckDB or pyarrow ([inventory selection](docs/internals/inventory-selection.md)).
- **Pattern inference from names alone:** `varve summary` uses the two-pass engine published standalone as [Pathshape](https://github.com/varveio/pathshape), a Go library and CLI. Pass 1 samples up to 65,536 names (reserving up to 32 slots for the largest files) to learn frozen rules; Pass 2 recounts every file for exact counts and byte totals ([internals](docs/internals/file-patterns.md)).
- **Local, read-only, typed:** Your local record and saved listings live in `~/.varveio` (Apache-2.0, no sign-up, no telemetry). The CLI, browser UI, and server share one [`api/v1/`](api/v1/) contract ([data model](docs/internals/model.md) · [back up](docs/guide/backup.md) · [restore](docs/guide/restore.md) · [known limits](docs/guide/known-limits.md)).

## Varve Cloud

Varve is Apache-2.0 and will stay open source. **Varve Cloud** is in development on the same data model and API for organizations managing shared storage: multi-account discovery and history, prefix-level access rollups and tag-scoped access, and simulated, owner-approved lifecycle plans. Managing a large storage estate? Email [hello@varve.io](mailto:hello@varve.io).

## Release status and license

Varve is at 0.x: minor releases may change commands, flags, or output (noted in release notes), while patch releases fix bugs without breaking them.

[Documentation](https://varve.io/docs) · [Report an issue](https://github.com/varveio/varve/issues) · [SECURITY.md](SECURITY.md) · [Code of Conduct](CODE_OF_CONDUCT.md) · Licensed under [Apache-2.0](LICENSE).
