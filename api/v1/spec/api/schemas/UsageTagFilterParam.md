# UsageTagFilterParam: rules

Given
more than once it is read as `TagFilter` reads a map, which is
how `queryPaths` matches `effective_tags`: the values given for
one key are alternatives, and a file must match one of them for
every key given (`tag=project=atlas&tag=project=orion&tag=owner=ana`
keeps the files of either project that are ana's). `KEY=`, with
nothing after the `=`, is the one condition a `TagFilter` does
not have, and belongs to the usage alone: it keeps the files
with no value of the key, and beside other values of the same
key it is one more alternative. The effective value comes from
the nearest registered path at or above the file that has the
key, above the path included. A condition with no `=`, or with
a KEY outside the grammar, is `INVALID_REQUEST` with
`details.field` `tag`.
