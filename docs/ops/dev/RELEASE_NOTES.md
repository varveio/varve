# Varve 0.5.0

<!-- Maintainers:
1. The release workflow does not read this file. It drafts the GitHub release with generated notes; paste this text in their place.
2. For a candidate, put the candidate's version in the title and in every `v0.5.0` link.
3. Under "Bundled versions", write the tags that go.mod names when you tag.
-->

Varve shows what is in your buckets and disks, what it costs and who owns it, from the command line or a browser.
This release finds file-name patterns with `varve patterns`, imports the reports that stores already make, and keeps the disks of other machines in one record.
It keeps its record in a new format and renames commands, flags and API fields, so read the next two sections before you upgrade.

To install it, see [Install Varve](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/install.md). New to Varve? Follow [Getting started](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/getting-started.md).

## Upgrading

Varve 0.5.0 refuses an older record and leaves it unchanged. Stop every `varve ui` and `varve serve`, and back up the record first.

- **From a 0.4.0 release candidate:** [convert the record](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/upgrade-a-record.md#convert-a-record-of-a-04-release-candidate) with a script. Your storages, registered paths, descriptions, tags, attributes and inventories are carried over, and so is which inventory is in use. Times are cut to the microsecond. A Bucket's stored patterns and statistics are carried over only for its inventory in use.
- **From 0.3.0 or earlier:** [create a new record](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/upgrade-a-record.md#create-a-new-record-after-030-or-earlier). You can carry over descriptions, tags and attributes, and you list each storage again.

Upgrade clients and the server together. Between 0.4.0-rc.2 and 0.5.0, adding a storage, changing its path or store options, importing a listing and `inventory analyze` fail. So does `refresh STORAGE:` from a 0.4.0-rc.2 client.

## What breaks

Each line compares with 0.4.0-rc.2. "0.3.0" marks a change that only users of 0.3.0 meet.

### Command line

- `varve summary` is now `varve patterns`.
- `summary --all` is now `patterns --full`, and `--fields` is now `--values`. Both are refused with `-o json` and `-o tsv`.
- `summary --patterns` and `--folders` are gone, and so is `--layouts` (0.3.0). The report chooses what to show.
- `ls` and `du` refuse `--refresh` with `--live` or `--max-duration`, with exit code 2 instead of 1.
- `refresh STORAGE:` refuses `--inventory`, `--max-duration`, `--max-entries` and `--require-full`, with exit code 2 instead of 1. Use them on a path below the root.
- An empty `--tag KEY=` on the `storage`, `machine` and `cloud-account` commands exits with 2 instead of 1.
- `du` of a bucket that does not exist exits with 1. It printed 0 files and exited with 0.
- `inventory create` exits with 1 when it finds no files and the inventory in use has some. The new inventory is kept and not put in use.
- `inventory import` of a local folder reads it on the client's machine, not the server's. From another machine, a listing can have at most 1 GiB.
- `inventory import` of a local folder copies the listing into the record, and a repeat makes another inventory. Unless retention is `all`, Varve keeps at most eight unused copies and deletes older ones.
- `inventory import` of a listing older than the whole-storage listing in use no longer replaces it. Run `varve inventory use ID` to use the older one.
  If the listing in use covers only one folder or key prefix, a whole-storage listing still replaces it, even an older one. Import with `--no-use` to prevent that.
- `inventory import` of a bucket address through `varve serve` needs `serve --allow-import-from PREFIX`.
- `--attr` with the same key twice stores both values. It kept the last one.
- A query refuses a size or time cut by a space, as in `size:>=1.2 KiB`. Write `size:>=1.2KiB`, or quote the value.
- A new Bucket with `--endpoint-url` puts the bucket name in the URL path. Use `--no-s3-path-style` for a store that needs it in the host name.
- `--slug` refuses five newly reserved words: `b2`, `r2`, `t3`, `tigris` and `vercel`. A storage or machine that has one keeps it, but `vercel:` no longer works as a target.
  Before or after the upgrade, give that storage or machine another slug: `varve storage edit vercel --slug NEW`, or `varve machine edit vercel --slug NEW`.
- Tag values and descriptions refuse control characters other than tab and line break. A tag value or a single attribute string holds at most 2,048 bytes, each of several attribute values 1,024, and a description 4,096.
- An address without its colon, such as `s3//bucket`, is refused with exit code 2 instead of being read as a path.
- An address with a signed URL's query, such as `?token=`, `?X-Amz-Date=` or `#sig=`, is refused with exit code 2 instead of being read as a key. To name a key that holds such text, type `STORAGE:KEY`.
- `serve --socket` without `--listen` refuses a path too long for a client to connect to: over 107 bytes on Linux. With `--listen` the server starts, and clients can use only the `--listen` address.

### HTTP API

The contract is version 2.0.0, still under `/api/v1`.

- `POST /storage` and `PATCH /storage/{storage}` take no `kind`, `protocol` or `settings`. Send `options` and `pricing_settings`, or `filesystem`. `POST` also takes `uri`; `PATCH` refuses it.
- `Storage.settings` is now `options`, `pricing_settings` and `filesystem`.
- `POST …/inventories/import` is now `POST …/inventories/commit`. It answers at once; poll `GET /inventories/{inventory}` until `status` ends.
- Under `varve serve`, `location` takes only a bucket address that `--allow-import-from` covers. Send a local listing through `POST …/drop-offs`, and commit its `handle` with the `manifest_digest`.
- `expected_manifest_digest` is now `manifest_digest`. Without it, a commit of a `location` takes whatever manifest is there.
- `POST …/analysis` is now `POST …/inventories/analyze`. It answers at once; poll `GET /inventories/{inventory}` until `analysis.status` ends.
- `POST …/path/refresh` refuses the root and never answers 202. Use `POST …/inventories` to list a whole storage.
- Public-bucket reads take `option=region=REGION` in place of `s3_region`, and answer with `options` in place of `s3_region`.
- `Inventory.ownership` is now `origin` (`server`, `client`, `imported`) and `files_kept` (`in_record`, `in_place`).
- `listing_started_at` and `listing_finished_at` can be null, and an attribute's value can be an array of strings.
- `…/file-patterns` is now `…/path-patterns`, and the error codes `FILE_PATTERNS_TIME_LIMIT` and `FILE_PATTERNS_ROW_LIMIT` are `PATH_PATTERNS_TIME_LIMIT` and `PATH_PATTERNS_READ_LIMIT` (0.3.0).

### JSON and TSV output

- `storage show` and `storage list -o json` change as `Storage` does above, and `inventory list` and `show` as `Inventory` does.
- `inventory analyze -o json`: `object_count` is now `file_count`, and `total_bytes` is now `size_bytes`.
- `storage remove -o json`: `external_inventory_locations` is now `in_place_inventory_locations`.
- `storage list -o tsv`, `--fields` and `--add-field` drop `region`, `endpoint_url`, `s3.profile`, `storage_account`, `path_style`, `redundancy` and `account_kind`. Read `options` and `pricing_settings`. The column order changed, so read columns by name.
- `inventory list -o tsv`: the column `ownership` is now `origin`.
- `patterns -o tsv` adds `display_pattern` as its second column, and `abstained` and `coverage` at the end. The first column is `pattern`; in 0.3.0 it was `template`, and so was the JSON member.
- A brace that is part of a name is written `\{` or `\}` in `pattern` and `display_pattern`; `example` shows the name as it is. TSV and JSON then double the backslash, as in any field.
- In the browser, **CSV of loaded rows** now gives file length in `size_bytes`. For a path on a disk it gave space on disk, which is now in the new column `allocated_bytes`. `unsized_files`, `unmeasured_entries` and `coverage` are new too, so read columns by name.
  A tag or attribute whose key is already a column's name gets its kind in front, as in `tag:coverage`.

### Record

- The record has a new format. Neither 0.3.0 nor a 0.4.0 release candidate can open it.
- Varve keeps times to the microsecond. An answer still has nine decimal digits, and the last three are zeros.

## New

- **Patterns.** `varve patterns` and the browser's **Patterns** tab show the repeating names that fill a folder or bucket, with counts and sizes. [Find file-name patterns](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/summarize-file-patterns.md).
- **Import a store's own report.** `inventory import --format` reads S3 Inventory, S3 Metadata, Google Cloud Storage inventory reports, Storage Insights and HDFS images in one step. [Import a report](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/import-a-report.md).
- **Disks of other machines.** Name a machine with `machine add`, and list its disks from there into one server's record. [Add a disk of another machine](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/add-a-disk-of-another-machine.md).
- **Buckets only you can read.** With `storage add --reader client`, the machine that runs the command reads the Bucket, not the server.
- **More stores.** Add Backblaze B2, Cloudflare R2, Tigris and Vercel Blob by `b2://`, `r2://`, `t3://` and `vercel://`, and HDFS by `hdfs://`. `varve protocol list` shows each store's options.
- **Check before you add.** `varve storage check` says whether Varve can read a Bucket.
- **Attributes with several values.** Use `--add-attr`, `--remove-attr KEY=VALUE` and `find --facet @KEY`. Storage takes attributes too.
- **One way to write sizes and times.** Flags and queries take `2k`, `now-2w`, `now-1.5h` and `2026-11-25`. Flags also take `2w` and `1.5h`. A time in year 0000 is refused: years run from 0001 to 9999.

## Fixed

- `du` of a mistyped bucket name no longer reports an empty bucket that costs $0.
- An empty disk no longer replaces a good listing, and neither does an unmounted one whose mount folder holds no files.
  If that folder can hold files of its own, add the disk with `--write-marker`, or mark it later with `varve storage write-marker SLUG`.
- Importing an old listing no longer replaces a newer listing of the whole storage.
- `size:>=1.2 KiB` in a query no longer matches nothing without a word.
- A usage report no longer mixes the figures of one inventory version with the coverage of the next.
- A path below a mount that the listing did not enter is no longer recorded as gone.
- In the browser, the `varve du` command under a filtered Overview now carries the filter.
- In the browser, the header of a page gives the total of the inventory in use, as the page below it does. A machine's header gives the same total as its Overview. It gave that of the disk at `/` alone.
- Cloudflare R2 Standard estimates use the price from January 1, 2027: $0.0185 per GB-month.
- Error messages mask the user and password of an address, or of a word such as `KEY:SECRET@bucket`, given as a target. The first known issue below says what they still print.
- `--verbose` lines, a report converter's messages and the progress line mask it too.

## Known issues

- Varve hides only some of the secrets that you type. In an address given as a target, such as `s3://KEY:SECRET@bucket/path` or `https://user:SECRET@host/path`, the user and password print as `[redacted]` in messages, with `-o json` and with `-v`. So do the user, query and fragment of a URL, if it is valid UTF-8, in the message that refuses it for `--endpoint` or `VARVE_ENDPOINT`. See [what a message hides](https://github.com/varveio/varve/blob/v0.5.0/api/v1/spec/cli/errors.md#what-a-message-hides).
  Other secrets can be printed as you typed them, also in a suggested step or with `-v`. Examples are a Vercel Blob token (`vercel_blob_rw_…`) given as a target or a flag's value, a token given to `--token-file` or `VARVE_TOKEN_FILE` in place of a file, and an endpoint URL cut off before its `@`, as in `https://user:SECRET`. `find --facet KEY`, with no `@` before KEY, repeats any `--endpoint` in the step that it suggests.
  A path that you register through a server is sent and stored with any secret in it. Keep credentials in the environment or in a profile, not in an address, and do not paste a token as an argument.
- A total of 8 EiB or more prints as a negative number. Ask for the folders below it, each under 8 EiB.
  `inventory create` of a storage that holds as much fails "for an unknown reason". Sparse files count at their full length.
- A disk with folders, none of which holds anything, is reported as incomplete, with `≥`. `varve du SLUG: --live` is right.
- Refreshing a registered parent folder shows 0 files, marked as truncated, for a registered folder below a directory that you can enter but not list. Refresh the registered folder itself to restore its figures.
- `register` accepts a mount point inside a recorded disk, and reports 0 files with full coverage. Add that disk with `varve storage add PATH --mount-only`.
- With `--anonymous`, a broken AWS configuration on your machine fails the read with "anonymous listing was denied". For that one command, unset `AWS_PROFILE` and point both other variables at an empty file:

  ```sh
  touch /tmp/empty
  env -u AWS_PROFILE AWS_CONFIG_FILE=/tmp/empty AWS_SHARED_CREDENTIALS_FILE=/tmp/empty \
    varve du s3://BUCKET --anonymous
  ```

- `patterns` can split one numbered series in two when a two-level tree of hexadecimal folders is beside it. Run `patterns` on the series' own folder.
- A size condition such as `-q 'size:>0'` leaves out files whose length the listing does not record, and prints no note. `du` without the condition says how many there are.
- An S3 Inventory report with no size for an object that you registered by its exact key is not put in use. [Add Size to the report, or register the object's folder in its place](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/troubleshooting.md#the-inventory-could-not-be-put-in-use).
- An S3 Inventory report made with a prefix filter does not say so. `--format s3-inventory` takes it for the whole bucket: totals drop, and registered paths outside the prefix are shown as absent, with no warning.
  Convert it with `varve swath import s3-inventory LOCATION --prefix PREFIX --output DIR`, then run `varve inventory import SLUG DIR`. [Import a report](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/import-a-report.md).
- An HDFS image, or a `--format listing` file without `listed_at`, is recorded as listed when you import it. An old one can replace a newer inventory in use. Give a listing its date with `--option listed_at=TIME`, and import an older image with `--no-use`.
- Through a proxy, a 504 during the last step of `inventory create` or `inventory import` reads as a failure, although the server can have recorded the listing. Check with `varve inventory list` before you repeat the command.
- When a provider does not answer, `inventory create` can take about ten minutes to fail, and does not say why.

For limits by design, see [Known limits](https://github.com/varveio/varve/blob/v0.5.0/docs/guide/known-limits.md).

## Bundled versions

- Swath, which lists storage: `v0.7.0`.
- Pathshape, which finds patterns: `v0.4.0`, algorithm `sample-frozen-24`. Varve 0.4.0-rc.2 used `sample-frozen-16`, so stored patterns can differ. `varve inventory analyze SLUG --pattern-counts fresh` finds them again.
- SeekParquet, which reads listings: `go/v0.6.0`.
