# Getting started

Find out which parts of the public 1000 Genomes bucket cost the most to store.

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
Region:               us-east-1
…
stderr> note: no paths registered yet
stderr>   to list this folder live: varve ls 1000genomes: --live
stderr>   to register a path: varve register <1000genomes:PATH>
```

You can now refer to the bucket by its short name, `1000genomes`.
You can list it without AWS credentials.

For a one-off size check, `du` can list the Bucket live when live listing is on and no inventory is in use.
Each live read sends LIST requests that the provider may charge to the owner.
For the cost table below, save a listing (an inventory) for fast repeat and offline reads. See [Inventories](../concepts/inventories.md).

## 3. List the bucket

The listing took about five seconds on the example run. Varve saves the object names and sizes in your record. The
owner pays for the roughly 1,000 LIST requests, so you would pay on your
own bucket.

<!-- example: continue -->
```console
$ varve inventory create 1000genomes
inv_dc8q3mm722vl93r9r9ig completed (477,714 files, 696.8 TiB), in use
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

With `--sort cost`, the most expensive prefix comes first. Here
`technical/` and `phase3/` each account for over $5,000 a month.

`COST/MO` estimates a month of storage at list prices. See [Cost estimates](../concepts/cost-estimates.md).

You can run `du` again offline because it reads the inventory in use.
See [The source of a figure](../concepts/source-of-a-figure.md).

You can stop here with the size and cost table. To track who owns a prefix, continue with the optional exercise below.

## 5. Choose a prefix to give an owner

<!-- example: continue -->
```console
$ varve ls 1000genomes:phase3/
Inventory as of 2026-12-03 17:08 UTC · 0s ago
NAME                KIND                 FILES       SIZE  MODIFIED   REGISTERED
data/               object_and_prefix  278,931  235.0 TiB  3906d ago
integrated_sv_map/  prefix               1,183  588.2 GiB  3907d ago
```

> **Note** In the `KIND` column, `object_and_prefix` means an object's key is also a prefix for other keys. Here the bucket has an object named `phase3/data/` and other objects whose keys start with `phase3/data/`.

Under `phase3/`, most of the bytes are in `data/`. The rest are in
`integrated_sv_map/`.

Suppose Dana looks after both parts of Phase 3. Use their parent prefix
for the next step, including the final slash in `1000genomes:phase3/`.

## 6. Describe and tag the prefix

Giving this prefix a description registers its address. Varve saves the description and owner in your local record.

<!-- example: continue -->
```console
$ varve edit 1000genomes:phase3/ --description "Phase 3 of the 1000 Genomes Project"
Registered 1000genomes:phase3/ (280,114 files, 235.6 TiB, from inventory inv_dc8q3mm722vl93r9r9ig of 2026-12-03 17:08 UTC)
Path:           1000genomes:phase3/
Description:    Phase 3 of the 1000 Genomes Project
Registered:     2026-12-03 17:09 UTC
…
```

Record Dana as the owner of the prefix.

<!-- example: continue -->
```console
$ varve tag 1000genomes:phase3/ owner=dana
Updated 1000genomes:phase3/
…
Tags:           owner=dana
…
```

## 7. Find the prefix again

<!-- example: continue -->
```console
$ varve find 1000genomes: --tag owner=dana
PATH                 KIND      FILES       SIZE  REFRESHED
1000genomes:phase3/  prefix  280,114  235.6 TiB  0s ago
```

Use `find` when you remember the owner. If you remember words from the
description, search for those words in the bucket.

<!-- example: continue -->
```console
$ varve search 'Genomes Project' --in 1000genomes:
PATH                 KIND      FILES       SIZE  REFRESHED
1000genomes:phase3/  prefix  280,114  235.6 TiB  0s ago
```

Use `--in` to keep the search inside the bucket. For the other fields
you can search, see the [search reference](../reference/cli/search.md).

## 8. Total the bucket by owner

<!-- example: continue -->
```console
$ varve find 1000genomes: --group-by owner
Inventory as of 2026-12-03 17:08 UTC · 1s ago
KEY    VALUE  PATHS    FILES       SIZE  COST/MO
owner  —          1  197,600  461.2 TiB  $10,862
owner  dana       1  280,114  235.6 TiB   $5,549
stderr> note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.
```

## Check it worked

Dana's row gives the size and monthly cost of the prefix you tagged.
The `—` under `VALUE` marks the 461.2 TiB that still has no owner
in your record.

## Next

- [Add a disk](add-a-disk.md)
- [Add a bucket](add-a-bucket.md)
- [Find registered paths](find-paths.md)
