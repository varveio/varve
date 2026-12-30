# Coverage

Coverage tells you whether Varve can account for every entry in the scope of a read.
It helps you judge whether a file count or size could be too low.
Wide `du` output shows `COVERAGE`, and `varve show TARGET` reports it on the `Coverage:` line.

## How it works

- `full` means the read reached every entry in scope. A listing of names alone can have full coverage and unknown sizes.
- `truncated` means a figure may be missing entries. Varve cannot certify it complete, even when the folder itself is readable.
- `≥` means “at least”. A grouped inventory count of `≥1` means Varve counted one file and there could be more.

A new inventory of a whole Filesystem records where each entry it could not read lies.
When those entries are its only shortfall, a path, a page of `ls` or a `du` report read from it is `truncated` only when it is at, above or below one of them, and counts only those.
A sibling folder gets exact figures and no warning. The unreadable folder's own row in `ls` shows `unreadable`.
The inventory's own coverage, `patterns`, grouped totals and a machine's usage stay `truncated` while the inventory has any unread entry.

An inventory that stopped early, or met too many unreadable entries to record, records only how many there were, so every path read from it is `truncated`.
So does an inventory listed by an earlier build of Varve: it stays inventory-wide `truncated` until you list it again.
A later refresh of a folder you have not registered records where its own unread entries lie.
A path in a range such a refresh read is then `truncated` only when it is at, above or below one of them.

An inventory bound applies at the time of the listing. Without an inventory,
grouped `find` adds saved path measurements. If paths overlap, that sum can
count a file twice.

## Example

A whole-disk inventory encountered one unread entry. For a readable folder that holds it,
`varve du TARGET -o wide` shows `truncated` under `COVERAGE` and prints the inventory’s unread count.

```text
note: 1 entry could not be read in this inventory
```

A live read of the same folder with `varve du TARGET --live -o wide` shows `full` when it reaches every entry.
For a registered path below the root, `varve refresh TARGET --require-full` saves a new measurement only after a complete read.
An incomplete read exits with status 1 and saves nothing.

A refresh of a folder you have not registered also saves a partial read, as a lower bound.
It exits 0 and prints the unread count and its reason.

```text
note: 2 entries could not be read (permission denied)
```

## What it does not do

Varve does not name the entries it could not read.
On a local disk, `find ./folder -xdev -print >/dev/null` reports the paths the current user cannot visit.

## Related

- [Lower bounds and unknown figures](sizes.md#lower-bounds-and-unknown-figures)
- [Coverage and missing figures](../../api/v1/spec/cli/output-coverage.md)
- [The signs beside a cost estimate](cost-estimates.md#the-signs-beside-an-amount)
