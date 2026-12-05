# Coverage

Coverage tells you whether Varve can account for every entry in the scope of a read.
It helps you judge whether a file count or size could be too low.
Wide `du` output shows `COVERAGE`, and `varve show TARGET` reports it on the `Coverage:` line.

## How it works

- `full` means the read reached every entry in scope. A listing of names alone can have full coverage and unknown sizes.
- `truncated` means a figure may be missing entries. Varve cannot certify it complete, even when the folder itself is readable.
- `≥` means “at least”. A grouped inventory count of `≥1` means Varve counted one file and there could be more.

An inventory bound applies at the time of the listing. Without an inventory,
grouped `find` adds saved path measurements. If paths overlap, that sum can
count a file twice.

## Example

A whole-disk inventory encountered one unread entry. For a readable folder on that disk,
`varve du TARGET -o wide` shows `truncated` under `COVERAGE` and prints the inventory’s unread count.

```text
note: 1 entry could not be read in this inventory
```

A live read of the same folder with `varve du TARGET --live -o wide` shows `full` when it reaches every entry.
For a registered path below the root, `varve refresh TARGET --require-full` saves a new measurement only after a complete read.
An incomplete read exits with status 1 and saves nothing.

## What it does not do

A whole-disk inventory keeps one unread count for the disk. It cannot tell you which folder contains an unread entry.
On a local disk, `find ./folder -xdev -print >/dev/null` reports the paths the current user cannot visit.

## Related

- [Lower bounds and unknown figures](sizes.md#lower-bounds-and-unknown-figures)
- [Coverage and missing figures](../../api/v1/spec/cli/output-coverage.md)
- [The signs beside a cost estimate](cost-estimates.md#the-signs-beside-an-amount)
