# InventoryResult: rules

## coverage

The counts and
any known sizes are then lower bounds, and no read from the
listing calls a path `absent`, wherever what was left out lies
(`refreshPath`, *What a read publishes* in spec/api/refreshPath-publication.md,
rule 2). In a managed listing,
a child that is gone when its metadata is requested
contributes nothing and does not truncate coverage, and
a child directory whose open or read fails during
enumeration counts as unread. A managed listing
records how many entries it could not read, not which:
every observation read from a listing with unread entries
is `truncated`, that count added to its `io_error`.
The listing records a verified folder at the top of another
mount as encountered. It contributes no blocks or other
figures and causes no shortfall. Paths below it are not
reached.
An external listing may be `truncated` without recording
where, and every observation read from such a listing is
`truncated` (rule 3).

## Related rules

- [What a read publishes](../refreshPath-publication.md#what-a-read-publishes)
