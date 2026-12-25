# varve storage list: rules

- When the list has no row, exit 0. With `table` and `wide`: the note `no storage added yet` with the steps `to add a folder of this machine: varve storage add PATH` and `to add a Bucket: varve storage add s3://BUCKET`. With `--kind filesystem` the note is `no Filesystems added yet` with the first step alone, and with `--kind bucket` `no Buckets added yet` with the second alone. The note and its steps are on standard error, and standard output stays empty. `tsv` prints its header row, and nothing with `--no-header`; JSON prints the answer whole; with either the note is not printed.

## The ADDRESS column

In a table, use [the root address](../targets-display.md#print-a-path-in-text), such as `archive:`. For a Filesystem without a slug the form is `machine:/path`, as in `mac:/System/Volumes/Data`.
In TSV, print `slug` using [the null encoding `\N`](../output-columns.md#encode-a-tsv-value).

## The OPTIONS column

In a table, print the members of `options` in name order as `name=value`, separated by a space, as TAGS are: `endpoint_url=https://minio.lab.example:9000 path_style=true region=us-east-1`.
Redact credentials, a query and a fragment in an option of class `endpoint`, such as `endpoint_url`. Print `—` for storage with no option.
In TSV, print the object as [compact JSON](../output-columns.md#encode-a-tsv-value): `{}` for a Bucket with no option and `\N` for a Filesystem.

## The PRICING SETTINGS column

In a table, print the members of `pricing_settings` as the OPTIONS column prints options, in the order of [`PricingSettings`](../../../openapi/components/schemas/PricingSettings.yaml).
Join two `data_locations` with `+`. Print `—` when nothing is stated.
In TSV, print the object as compact JSON, and `\N` when it is null.

## The INVENTORY DIGEST column

When `inventory_use` is null, use [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The INVENTORY PUBLISHED column

When the publication time or `inventory_use` is null, use [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The IN USE SINCE column

When `inventory_use` is null, use [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The MACHINE column

In a table, use the slug of the machine identified by `filesystem.machine_id`. Print `—` for a Bucket.
