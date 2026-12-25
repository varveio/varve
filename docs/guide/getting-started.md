# Getting started

Find out which parts of the public 1000 Genomes bucket cost the most to store,
then record who owns one and see how much has no owner.

## Before you begin

You need a network connection to list the public bucket.

## 1. Install Varve

Put the `varve` command on your path by following [Install Varve](install.md).
Check that your shell can find it.

<!-- example: seed=empty -->
```sh
varve version
```

## 2. Add the public bucket

<!-- example: continue bucket=1000genomes -->
```console
$ varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
Added Bucket 1000genomes
Address:              1000genomes:
…
Access:               anonymous
Reader:               server
Region:               us-east-1
…
stderr> note: no paths registered yet
stderr>   to list this folder live: varve ls 1000genomes: --live
stderr>   to register a path: varve register <1000genomes:PATH>
```

You can now refer to the bucket by its short name, `1000genomes`.
You can list it without AWS credentials.

## 3. List the bucket

Save a listing (an inventory) for the cost table. Live reads also show estimated costs. Varve saves the object names and sizes in your record.
Listing this bucket took 5.1 s on a 16-vCPU Arm VM in the [measured run](../../README.md#try-it-on-a-public-bucket).

The owner pays for the roughly 1,000 LIST requests, so you would pay on your
own bucket.

<!-- example: continue -->
```console
$ varve inventory create 1000genomes
inv_dc8q3mm722vl93r9r9ig completed (477,714 files, 696.8 TiB), in use
stderr> note: grouped totals of 1000genomes need an inventory analysis of the inventory now in use
stderr>   to store its totals: varve inventory analyze 1000genomes
stderr> note: 1000genomes keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit 1000genomes --inventory-retention all
```

Wait for the line ending in `in use`. The file count and size on that
line describe the whole bucket.

## 4. See sizes and monthly costs

<!-- example: continue -->
```console
$ varve du 1000genomes: -d 1 --sort cost
Inventory as of 2026-12-03 17:08 UTC · 0s ago
PATH                          FILES       SIZE  COST/MO
1000genomes:                477,714  696.8 TiB  $16,411
technical/                  118,663  242.1 TiB   $5,701
phase3/                     280,114  235.6 TiB   $5,549
phase1/                      21,748   89.1 TiB   $2,098
…
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

The first row totals the bucket. The rows below it group objects whose keys
start with the same prefix, such as `phase3/`.
The folder rows, including those omitted here, account for 477,695 files.
The bucket total includes 19 more objects directly at the root.

With `--sort cost`, the most expensive prefix comes first. Here
`technical/` and `phase3/` each account for over $5,000 a month.

`COST/MO` estimates a month of storage at list prices. See [Cost estimates](../concepts/cost-estimates.md).

You can run `du` again offline because it reads the inventory in use.
See [The source of a figure](../concepts/source-of-a-figure.md).

## 5. Describe a prefix

List the children of `phase3/` to choose a prefix to describe.

<!-- example: continue -->
```console
$ varve ls 1000genomes:phase3/
Inventory as of 2026-12-03 17:08 UTC · 0s ago
NAME                KIND                 FILES       SIZE  MODIFIED   REGISTERED
data/               object_and_prefix  278,931  235.0 TiB  3906d ago
integrated_sv_map/  prefix               1,183  588.2 GiB  3907d ago
```

> **Note** In the `KIND` column, `object_and_prefix` means an object's key is also a prefix for other keys. Here the bucket has an object named `phase3/data/` and other objects whose keys start with `phase3/data/`.

Most of the bytes under `phase3/` are in `data/`, and the rest are in
`integrated_sv_map/`. Describe their parent prefix, including the final
slash in `1000genomes:phase3/`.

Giving a prefix a description registers its address. Varve saves the
description in your local record and writes nothing to the bucket.

<!-- example: continue -->
```console
$ varve edit 1000genomes:phase3/ --description "Phase 3 of the 1000 Genomes Project"
Registered 1000genomes:phase3/ (280,114 files, 235.6 TiB, from inventory inv_dc8q3mm722vl93r9r9ig of 2026-12-03 17:08 UTC)
Path:           1000genomes:phase3/
Description:    Phase 3 of the 1000 Genomes Project
Registered:     2026-12-03 17:09 UTC
…
```

Search for words from the description to find the prefix again. `--in`
keeps the search inside the bucket.

<!-- example: continue -->
```console
$ varve search 'Genomes Project' --in 1000genomes:
PATH                 KIND      FILES       SIZE  REFRESHED
1000genomes:phase3/  prefix  280,114  235.6 TiB  0s ago
```

## 6. Record its owner

Suppose Dana looks after Phase 3. Tag the prefix with Dana as its owner.
Tags apply to everything below the prefix.

<!-- example: continue -->
```console
$ varve tag 1000genomes:phase3/ owner=dana
Updated 1000genomes:phase3/
…
Tags:           owner=dana
…
```

## 7. See owned and unowned space

Grouped totals come from the totals an inventory analysis stores for the
registered paths. Analyze the inventory in use, which reads it once and
writes nothing to the bucket.

<!-- example: continue -->
```console
$ varve inventory analyze 1000genomes
Analyzed 477,714 objects into 2 registered paths of 1000genomes from inv_dc8q3mm722vl93r9r9ig in …
…
```

Registering or unregistering a path keeps the Bucket analyzed: a new
path's totals are read from the inventory under it. Run the analysis again
after you put another inventory in use.

Total the bucket by owner.

<!-- example: continue -->
```console
$ varve find 1000genomes: --group-by owner
Inventory as of 2026-12-03 17:08 UTC · 1s ago
KEY    VALUE  PATHS    FILES       SIZE  COST/MO
owner  —          1  197,600  461.2 TiB  $10,862
owner  dana       1  280,114  235.6 TiB   $5,549
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

Dana's row gives the size and monthly cost of the prefix you tagged.
The `—` under `VALUE` marks the 461.2 TiB that still has no owner
in your record. The two rows add up to the bucket total.

## Next

- [Find registered paths](find-paths.md)
- [Total sizes by owner](total-by-owner.md)
- [Add a bucket](add-a-bucket.md)
- [Add a disk](add-a-disk.md)
