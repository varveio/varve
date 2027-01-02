# Import a report

Turn a report that a store or another tool already made into an inventory, without listing the storage.

## Before you begin

Find the format of your report, and add its storage if the record does not have it.

| `--format` | The report | Its location | Goes into |
| --- | --- | --- | --- |
| `s3-inventory` | Amazon S3 Inventory, in CSV, Parquet or ORC | Its `manifest.json` or the folder of that file, local or at `s3://` | An S3 Bucket |
| `s3-metadata` | The live inventory table of Amazon S3 Metadata | `s3://BUCKET`, or a local copy of the table | An S3 Bucket |
| `gcs-inventory` | A Google Cloud Storage inventory report in Parquet | Its manifest file, local or at `gs://` | A GCS Bucket |
| `gcs-insights` | Storage Insights, linked to BigQuery | `bq://PROJECT.DATASET` | A GCS Bucket |
| `hdfs-fsimage` | An HDFS NameNode image | A local file | An `hdfs://` Filesystem |
| `listing` | A listing of any other source, in Parquet with a `key` column | A local file or folder | An `--import-only` Filesystem |

For the last two, add the storage like this:

```sh
varve storage add hdfs://analytics --slug analytics
varve storage add --import-only https://data.example/ --slug opendata
```

Some reports need the `duckdb` command on the machine that converts them:

- `s3-metadata` always does, in version 2.0 or later.
- `s3-inventory` does for ORC.
- Every other format but `hdfs-fsimage` does only when Varve cannot sort the rows in memory.

## 1. Import the report

A report has to cover the whole storage.
An S3 Inventory report made with a prefix filter does not say that it is partial, so Varve cannot warn you.
It replaces the whole listing, and Varve then calls registered paths outside the prefix `absent`.
For such a report, follow [A report of one prefix](#a-report-of-one-prefix) instead.

Varve converts the report into a listing, checks that it is of this storage, and keeps the listing in the record.
Reading a report in a cloud store uses your credentials, and its owner can be charged.
For `gcs-insights`, BigQuery bills the project that runs the queries, up to 20 GiB unless you set `--option max_bytes_billed=SIZE`.

```sh
varve inventory import archive s3://example-reports/archive/2026-11-24T01-00Z/ --format s3-inventory
```

Give the options of a format with `--option KEY=VALUE`, such as `--option s3_region=eu-west-1`.
`varve inventory import --help` lists the options of each format.

The new inventory goes into use unless a newer listing of the whole storage is.
`--no-use` keeps the current one in use, except when [the server converts the report](#through-a-server), which refuses the flag.
A `listing` imported with `--option partial=true` is recorded with [truncated coverage](../concepts/coverage.md) and is not put in use.

### A report of one prefix

If the S3 Inventory configuration has a prefix filter, such as `logs/`, convert the report with that prefix, then import the listing without `--format`:

```sh
varve swath import s3-inventory s3://example-reports/archive/2026-11-24T01-00Z/ --prefix logs/ --output logs-listing
varve inventory import archive logs-listing
```

The inventory covers `logs/` alone, and registered paths outside it keep their measurements.
If an inventory of the whole Bucket is in use, it stays in use. To read the new one instead, [switch the inventory in use](switch-inventories.md).

### In the browser

Open the storage's **Inventories**, and under **Import a report** choose the format, give the location and click **Import report**.
The browser imports only reports that the server can convert. For any other, it shows the command to run.

### Through a server

With `--endpoint`, the server converts a report at a cloud address when it reads the storage itself.
It uses its own credentials, and its own `duckdb` for `s3-metadata`.
Its operator has to allow the whole bucket of the report:

```sh
varve serve --allow-import-from s3://example-reports
```

A local report is converted where you run the command, which then sends the listing to the server.
So is one with an option that names something on your machine, such as `s3_profile`, and one whose required `duckdb` the server lacks.

`--no-use` does not work when the server converts the report: the command stops with `--no-use cannot be used with server-side report conversion` and imports nothing.
Import without the flag, then [switch the inventory in use](switch-inventories.md) to go back to the earlier one.
With the `latest` [retention setting](../concepts/inventories.md#how-many-listings-varve-keeps), there can be nothing to go back to:
an earlier inventory that the server or a client listed, or that the server converted from a report, is deleted when the new one goes into use.

## Check it worked

The receipt names the report and its time:

```text
inv_dcqd07h53gtleilqohl0 completed (40 files, 4.7 KiB), in use
…
Report:           s3-inventory from 2026-11-24 01:00 UTC
Current through:  2026-11-22 01:00 UTC
```

A store's report can lack changes made shortly before its time, so Varve takes it to be current through 48 hours earlier.
It does not replace a newer measurement, and does not call a path you registered since then missing.
A live refresh does not write into it.
[The rule](../../api/v1/spec/api/schemas/InventoryResult.md#current_through).

An HDFS image, or a `listing` that you give no date, is shown as `Listed` at the time you import it, however old it is.
Give the date of a `listing` with `--option listed_at=2026-12-01`.

If the conversion fails on your machine, the error says why, and `--verbose` adds the conversion's log.
If it fails on the server, the cause can be in a log on the server's machine, which `--verbose` does not show.
[Find that log](troubleshooting.md#the-report-could-not-be-converted).

## Next

- [Switch the inventory in use](switch-inventories.md)
- [Import a listing](import-a-listing.md) that Swath made
- [The import reference](../reference/cli/inventory-import.md)
