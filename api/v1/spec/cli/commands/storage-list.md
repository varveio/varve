# varve storage list: rules

- When the list has no row, exit 0. With `table` and `wide`: the note `no storage added yet` with the steps `to add a folder of this machine: varve storage add PATH` and `to add a Bucket: varve storage add s3://BUCKET`. With `--kind filesystem` the note is `no Filesystems added yet` with the first step alone, and with `--kind bucket` `no Buckets added yet` with the second alone. The note and its steps are on standard error, and standard output stays empty. `tsv` prints its header row, and nothing with `--no-header`; JSON prints the answer whole; with either the note is not printed.

## The ADDRESS column

In a table, use [the root address](../targets-display.md#print-a-path-in-text), such as `archive:`. For a Filesystem without a slug the form is `machine:/path`, as in `mac:/System/Volumes/Data`.
In TSV, print `slug` using [the null encoding `\N`](../output-columns.md#encode-a-tsv-value).

## The REGION column

Read `settings.region` for S3 and Azure, or `settings.location` for GCS.

## The PATH STYLE column

Use `settings.path_style` for an S3 Bucket: `yes` or `no` in a table. Leave the cell empty for any other storage.
In TSV, use [the wire values and null encoding](../output-columns.md#encode-a-tsv-value): `true`, `false` or `\N`.

## The INVENTORY DIGEST column

When `inventory_use` is null, use [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The INVENTORY PUBLISHED column

When the publication time or `inventory_use` is null, use [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The IN USE SINCE column

When `inventory_use` is null, use [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The MACHINE column

In a table, use the slug of the machine identified by `settings.machine_id`. Print `—` for a Bucket.
