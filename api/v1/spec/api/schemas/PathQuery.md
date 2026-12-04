# PathQuery: rules

## group_sort

`shown_bytes` adds up the figure each path that adds is
shown by, the known part of each: a Filesystem path's space
on disk and a Bucket path's length, so it orders a value
with paths of both kinds too, whose `allocated_bytes` is
null. `size_bytes` is the length of the files, and
`allocated_bytes` the value's `allocated_bytes`, the space
on disk alone. A value whose figure is null comes after
every value that has one; under `shown_bytes` that is a
value to which no path adds, and under `path_count` there
is none. Values equal in it,
and those null in it, are ordered by value, comparing bytes,
the null value last. `group_limit` is applied after the order is settled.
