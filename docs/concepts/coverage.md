# Reading coverage

Coverage tells you how much of the requested scope Varve read. Look for
`COVERAGE` in `varve du TARGET -o wide` or `Coverage:` in `varve show TARGET`.

## How it works

- `full` means the read reached every entry in scope. A listing of names alone can have full coverage and unknown sizes.
- `truncated` means the read stopped early or left something out. A measured count or size covers only what Varve could read.
- `≥` means “at least”. For example, `≥1` in a grouped inventory result means the listing counted one file. An unread folder could hold more.

A whole-disk inventory gives the same unread count for every folder.
For the difference between a bare figure with a note and a grouped total
marked `≥`, see [Lower bounds and unknown figures](sizes.md#lower-bounds-and-unknown-figures).

An inventory bound applies at the time of the listing. Without an inventory,
grouped `find` adds saved path measurements. If paths overlap, that sum can
count a file twice.

## Example

If a readable folder shows `truncated` from inventory, run
`varve du TARGET --live -o wide` to check its coverage now.
To locate current traversal errors on a local disk, run
`find ./folder -xdev -print >/dev/null` as the user who made the listing.
The operating system's `find` names the paths it cannot visit on standard error.

To update a registered path below the root only with a complete read,
use `varve refresh TARGET --require-full`. An incomplete read exits with
status 1 and saves nothing.

## Related

- [Coverage and missing figures](../../api/v1/spec/cli/output-coverage.md)
- [The signs beside a cost estimate](cost-estimates.md#the-signs-beside-an-amount)
