# getRecord: rules

**The status view.** With `view=status` the answer has one
member more, `status` (`RecordStatus`): where the client's
folder is in the record, how much the record holds, which
inventories are on their way or stopped, and what was measured
when. It is a view of this read and no read of its own, so that
what a server can do is answered in one place. It is asked for
because it makes counts the plain read does not: without `view`
the answer is as it is above and has no `status`. The view is a
single read of the record. It never lists storage, settles no
inventory, and like the plain read creates no home and no
database: a home with no record answers `own_machine: null` and a
status of zero counts. `location`, `include`, `under` and `tag`
belong to the view, and one given without `view=status` is
`INVALID_REQUEST` with `details.field` its name. Only the
placement examples (`conventions`) are scoped by `under` and
`tag`. A repeated `tag` is read as `TagFilter` reads a map, as
`KEY:a,b` matches in `PathFilter.query`: `tag=project=atlas&tag=project=orion&tag=owner=ana`
keeps the paths of either project that are ana's. The server is sent no address a person typed: the client
resolves it to exact identities before it asks (`location`,
`under`), and the answer names every place by its storage's ID
and its exact path (`StoragePath`), with optional display data
for the location and its nearest registration (`RecordStatus.here`).
Experimental.
