# RecordStatus: rules

The record's own members
are beside it in
`Record`, and it repeats none of them. Every count is of
the whole record as this one read found it; the read settles no
inventory, so a listing whose lister has stopped and that
nothing has settled yet is counted in the status the record
last wrote for it. Only the examples have a size budget:
`conventions.items` is at most 4 KiB, measured as the UTF-8 JSON
of the array including escaping. An example that would take it
over the budget is dropped whole and `more` is true; an empty
array always fits. Every other member, among them `here` with
the nearest registration's effective tags, `counts`,
`activity`, `measurements` and the applied `under` and `tags`,
is kept whole and exact, so the status as a whole has no size
cap. Every place keeps its exact identity: a storage's ID and a path.

## conventions_error

The status is answered all the same, 200, with
every other member as it is without the examples. A status
whose examples were asked for has exactly one of the two
members: `conventions` when they were read, and this one,
with `conventions` left out, when they were not. So examples
that failed are told from examples that were not asked for,
which have neither member. The member is left out when the
examples were read and when they were not asked for, and is
never null, as `Inventory.storage_match` is left out and
never null. A request the view itself refuses (`getRecord`,
*The status view* in spec/api/getRecord.md) is refused whole and has
no status.
Experimental.

## Related rules

- [The status view](../getRecord.md)
- [Inventory.storage_match](Inventory.md#storage_match)
