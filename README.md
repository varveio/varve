<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/guide/images/varve-lockup-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/guide/images/varve-lockup-light.png">
    <img alt="Varve" src="docs/guide/images/varve-lockup-light.png" width="216">
  </picture>
</p>

<p align="center">
  <strong>See what's in your buckets and disks, what it costs, and who owns it.</strong><br>
  S3, GCS, Azure, and local filesystems. Never modifies your buckets or files. One Go binary.
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#patterns">Patterns</a> ·
  <a href="https://demo.varve.io/nf-core">Live 59 TiB demo</a> ·
  <a href="https://preview-pattern-cinema.varve-io.pages.dev/preview/xray/essay/">Interactive 697 TiB essay</a> ·
  <a href="https://varve.io/docs">Docs</a>
</p>

<p align="center">
  <a href="https://github.com/varveio/varve/actions/workflows/ci.yml"><img src="https://github.com/varveio/varve/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/varveio/varve/releases"><img src="https://img.shields.io/github/v/release/varveio/varve?label=release&color=143c44" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-143c44" alt="Apache-2.0 license"></a>
</p>

![varve du 1000genomes: adaptive prefix tree showing 697 TiB across 478,000 objects, share bars, newest dates, $16,411/mo cost estimates, and registered paths](docs/guide/images/du-1000genomes.png)

*697 TiB across 477,714 objects in the public [1000 Genomes](https://registry.opendata.aws/1000-genomes/) S3 bucket, saved in 5.1 s (1,039 LIST requests, about half a cent at list price). `COST/MO` estimates monthly storage at S3 list prices ([how costs are estimated](docs/concepts/cost-estimates.md)); `REG` marks paths annotated in your local record.*

<a id="patterns"></a>

## Summarize repeating file-name patterns

![varve summary s3://1000genomes/1000G_2504_high_coverage/ --anonymous showing 9 inferred patterns covering 99% of 6,659 files (49.3 TiB) with paired companion suffixes](docs/guide/images/summary-1000genomes.png)

*Inside the `1000G_2504_high_coverage/` row from the tree above (49.3 TiB, $1,161/mo), nine inferred patterns explain 99% of the files (6,624 of 6,659) and >99% of the bytes, pairing companion suffixes like `.cram` with `.cram.crai` from names alone ([Summarize file-name patterns](docs/guide/summarize-file-patterns.md) · standalone [Pathshape](https://github.com/varveio/pathshape) · [697 TiB visual essay](https://preview-pattern-cinema.varve-io.pages.dev/preview/xray/essay/)).*

## Record who owns it and explore in a browser

![Varve browser UI on the 697 TiB 1000 Genomes bucket filtered to ext:cram (142 TiB, 20%), showing ranked folders with saved descriptions and expanded Tags by cost bars for project and kind](docs/guide/images/varve-overview-1000genomes.png)

*Attach descriptions and inheritable `key=value` tags in your local SQLite record, then filter by extension, size, or age and break down costs by tag in `varve ui`. Try the hosted [59 TiB `nf-core` live demo](https://demo.varve.io/nf-core) (or query it from the CLI with `VARVE_ENDPOINT=https://demo.varve.io/nf-core`; see [The server](docs/concepts/server.md)).*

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

## Try it on 1000 Genomes

The [1000 Genomes](https://registry.opendata.aws/1000-genomes/) S3 bucket is public and needs no AWS credentials. Save one listing, then run `du` and `summary` offline (or run `varve summary s3://1000genomes/1000G_2504_high_coverage/ --anonymous` directly without saving an inventory):

<!-- example: seed=empty bucket=1000genomes -->
```sh
varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
varve inventory create 1000genomes
varve du 1000genomes:
varve summary 1000genomes:1000G_2504_high_coverage/
```

See [Add a bucket](docs/guide/add-a-bucket.md) for your own AWS, GCS, Azure, or S3-compatible buckets.

### Tag paths and group costs by owner

Attach a description and `owner` tag to `phase3/`, run `inventory analyze` to roll stored sizes up across every registered path, and total the whole bucket by owner:

<!-- example: continue -->
```sh
varve edit 1000genomes:phase3/ --description "Phase 3 of the 1000 Genomes Project"
varve tag 1000genomes:phase3/ owner=me
varve inventory analyze 1000genomes
```

<!-- The output shown is from the real bucket, read on 2026-12-03; TestExamples runs this command against a stand-in for it. -->
<!-- example: continue -->
```console
$ varve find 1000genomes: --group-by owner
Inventory as of 2026-12-03 08:41 UTC · 0s ago
KEY    VALUE  PATHS    FILES       SIZE  COST/MO
owner  —          1  197,600  461.2 TiB  $10,862
owner  me         1  280,114  235.6 TiB   $5,549

note: 2 rows
note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

Tags inherit down the tree unless a nested path overrides the same key, and every object counts once ($5,549 + $10,862 = $16,411). The `—` row totals the 197,600 untagged objects. Descriptions and tags persist in your local SQLite record across every re-listing ([grouped figures](docs/internals/grouped-figures.md) · [tag from another tool](docs/guide/tag-from-another-tool.md)).

## Your own disk

The same commands work on local disks, external drives, and mounted network shares. With no inventory saved, `du` and `summary` walk the folder live and report space on disk:

<!-- example: seed=empty disk=~/code -->
```sh
varve storage add ~/code --slug home
varve du ~/code -d 1
varve summary ~/code
```

See [Add a disk](docs/guide/add-a-disk.md), [List a storage](docs/guide/list-a-storage.md), and [Summarize a local folder](docs/guide/summarize-file-patterns.md#3-summarize-a-local-folder).

## Beside what you already use

- **`du`, `ncdu`, `s5cmd du`, `rclone ncdu`:** Fast one-off tree inspection (and `ncdu -o` exports locally). Varve uses one workflow across filesystems and S3/GCS/Azure buckets, adds prefix cost estimates and file-name patterns, and keeps descriptions and inheritable tags across re-listings.
- **Provider dashboards and prefix cost reports:** Scoped to one cloud provider, often with setup or depth limits. Varve works across providers and filesystems and groups sizes and costs by the tags you define at any depth.
- **Native bucket and object tags:** Mutate storage and do not inherit across prefixes. Varve keeps tags in your local record without touching storage and propagates them down the tree.
- **Spreadsheets and wikis:** Drift from live sizes and costs. Varve keeps notes beside measurements that update on every re-listing.

## How it works

- **Parallel bucket listing:** Powered by [Swath](https://github.com/varveio/swath), which splits key ranges dynamically across workers — 37M NOAA objects in 60.9 s on 4 vCPUs ([field guide](https://varve.io/swath/field-guide/)) and 1.09B objects in 238 s on 64 vCPUs ([`sentinel-cogs` run](https://github.com/varveio/swath/blob/v0.5.0-rc.6/docs/measurements/listing-runs.md#sentinel-cogs-2026-11-17)).
- **Plain Parquet inventories:** Listings use [SeekParquet](https://github.com/varveio/seekparquet) — sorted, key-disjoint Parquet parts queried directly with no database import and readable by DuckDB or pyarrow ([inventory selection](docs/internals/inventory-selection.md)).
- **Pattern inference from names alone:** `varve summary` uses the two-pass engine published standalone as [Pathshape](https://github.com/varveio/pathshape) (Go library and CLI): Pass 1 samples names to learn frozen rules, Pass 2 recounts every file for exact counts and byte totals ([internals](docs/internals/file-patterns.md)).
- **Local, typed record:** Your SQLite record and saved listings live in `~/.varveio` (Apache-2.0, no sign-up, no telemetry). The CLI, browser UI, and server share one [`api/v1/`](api/v1/) contract ([data model](docs/internals/model.md) · [back up](docs/guide/backup.md) · [restore](docs/guide/restore.md) · [known limits](docs/guide/known-limits.md)).

## Varve Cloud

Varve is Apache-2.0 open source. **Varve Cloud** uses the same data model and API for organizations managing shared storage: multi-account discovery and history, prefix-level access rollups and tag-scoped access, and simulated, owner-approved lifecycle plans. Managing a large storage estate? Email [hello@varve.io](mailto:hello@varve.io).

## Release status and license

Varve is at 0.x: minor releases may change commands, flags, or output (noted in release notes), while patch releases fix bugs without breaking existing commands, flags, or output.

[Documentation](https://varve.io/docs) · [Report an issue](https://github.com/varveio/varve/issues) · [SECURITY.md](SECURITY.md) · [Code of Conduct](CODE_OF_CONDUCT.md) · Licensed under [Apache-2.0](LICENSE).
