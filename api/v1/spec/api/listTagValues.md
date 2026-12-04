# listTagValues: rules

`basis` says which registered paths give a value its row and
its `path_count`. Under `set`, the default, they are the paths
the key is set on directly, each counted under the value it
sets. Under `effective` they are the paths the key applies to,
each counted under its effective value (`Path.effective_tags`):
the paths that set the key, and the registered paths below them
that inherit it. With `project=atlas` set on `atlas` and nothing
set on the registered `atlas/runs` below it, the value `atlas`
has a `path_count` of 1 under `set` and of 2 under `effective`.
The values are the same set under either, since a value that
applies somewhere is set somewhere; the order of the values,
`include_varve` and the paging by `cursor` are the same too,
and a cursor continues only the basis that issued it.
