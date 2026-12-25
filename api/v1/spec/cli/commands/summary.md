# varve summary: rules

These rules describe what the command reads and prints. The operation rules describe how it finds patterns. [`getPathPatterns`](../../api/getPathPatterns.md)

- [Summary report and view selection](summary-report.md)
- [Summary pattern rows](summary-patterns.md)
- [Summary pattern totals and folders](summary-views.md)
- [Summary steps and field details](summary-details.md)
- [Summary machine output and notes](summary-formats.md)
- [Summary inventory reads and coverage](summary-inventory.md)

## Refresh before reading

`--refresh` refreshes the target and reads from the updated
inventory in use. See [Refresh before an inventory read](../one-command-one-operation.md#refresh-before-an-inventory-read).

At the root, offer `varve inventory create STORAGE`. With
`--live`, `--max-duration`, no inventory in use, an inventory that is not `refreshable`
or a refresh that leaves something out or cannot update the inventory,
refuse and offer the same read with `--live` where that read is supported.
With live listing off, offer `varve storage edit STORAGE --live-listing`.
For a disk on another machine, direct the live read to that machine.
