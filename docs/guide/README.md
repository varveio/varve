# Varve user guide

Use the steps with your own storage, or try each page’s example in a new folder
and a separate record. See [The record](../concepts/record.md).

## First time here

1. [Install Varve](install.md).
2. [Get your first size and cost table](getting-started.md) from a public Bucket.
3. [See sizes by folder](see-sizes.md) on your own storage.
4. [Open the browser](open-the-browser.md) to explore your record.

## Where a figure comes from

| Source | What it is | How you can tell |
| --- | --- | --- |
| Live | What the storage holds when you ask | `Listed live at` above the table |
| Inventory | A saved listing, readable with the storage out of reach | `Inventory as of` above the table |
| Recorded measurement | The figure saved when a registered path was last measured | The `REFRESHED` column, or `Path measured` in `show` |

Two commands can show different figures for one folder. See [The source of a figure](../concepts/source-of-a-figure.md).

## Which command answers your question

| To see | Run | Guide |
| --- | --- | --- |
| Folder sizes and estimated monthly bucket costs | `varve du` | [See sizes by folder](see-sizes.md) |
| File-name patterns, counts, and sizes in a bucket or folder | `varve summary` | [Summarize file-name patterns](summarize-file-patterns.md) |
| What one folder holds, registered or not | `varve ls` | [Browse a folder](browse-a-folder.md) |
| The paths you registered at or below a folder | `varve paths` | [Find registered paths](find-paths.md) |
| Registered paths that match tags, size or age | `varve find` | [Find registered paths](find-paths.md) |
| Registered paths whose path, description or direct tag values hold your words | `varve search` | [Find registered paths](find-paths.md) |

## Add storage and list it

- [Add a bucket](add-a-bucket.md)
- [Add a disk](add-a-disk.md)
- [Add a disk of another machine](add-a-disk-of-another-machine.md)
- [List a whole storage](list-a-storage.md)

## Read sizes and costs

- [See sizes by folder](see-sizes.md)
- [Summarize file-name patterns](summarize-file-patterns.md)
- [Break down a bucket's cost](break-down-a-cost.md)
- [Browse a folder](browse-a-folder.md)

## Describe folders and find them again

- [Register a path](register-a-path.md)
- [Tag a path](tag-a-path.md)
- [Find registered paths](find-paths.md)
- [Total sizes by owner](total-by-owner.md)
- [Refresh a path](refresh-a-path.md)

## More with paths

- [Register many paths from a file](register-many-paths.md)
- [Set tags from another tool](tag-from-another-tool.md)
- [Update the record after a move](after-a-move.md)
- [Remove something from the record](remove-from-the-record.md)
- [Refresh on a schedule](refresh-on-a-schedule.md)

## More with storage

- [Add a bucket at an S3-compatible store](add-an-s3-compatible-bucket.md)
- [Change a storage's settings](change-storage-settings.md)
- [Mark a disk](mark-a-disk.md)
- [Record a cloud account](record-a-cloud-account.md)

## More with inventories

- [Import a listing](import-a-listing.md)
- [Import a report](import-a-report.md) that the store made
- [Switch the inventory in use](switch-inventories.md)
- [Compare two inventories](compare-inventories.md)

## Browser, server and scripts

- [Open the browser](open-the-browser.md)
- [Serve the browser behind a proxy](serve-behind-a-proxy.md)
- [Serve a record](serve-a-record.md)
- [Connect to a server](connect-to-a-server.md)
- [Use output in scripts](use-output-in-scripts.md)

## Keep the record safe

- [Back up the record](backup.md)
- [Back up a record that is in use](back-up-a-running-record.md)
- [Restore the record](restore.md)
- [Upgrade a record](upgrade-a-record.md)

## When something is wrong

- [Troubleshooting](troubleshooting.md)
- [Known limits](known-limits.md)

## Concepts

- [The record](../concepts/record.md)
- [Storage](../concepts/storage.md)
- [Targets](../concepts/targets.md)
- [Registered paths](../concepts/registered-paths.md)
- [Tags](../concepts/tags.md)
- [Inventories](../concepts/inventories.md)
- [Listings sent to a server](../concepts/sent-listings.md)
- [The source of a figure](../concepts/source-of-a-figure.md)
- [Refresh](../concepts/refresh.md)
- [Size and space on disk](../concepts/sizes.md)
- [Cost estimates](../concepts/cost-estimates.md)
- [The server](../concepts/server.md)
