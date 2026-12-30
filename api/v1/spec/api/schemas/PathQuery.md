# PathQuery: rules

## group_sort

`size` adds up the figure each path that adds is shown by, the known
part of each: the space on disk of a path of a machine's Filesystem and
the length of a path of any other storage, so it orders a value with paths of both kinds too, whose
`allocated_bytes` is null. `file_size` is the length of the files
(`size_bytes`), `on_disk` the value's `allocated_bytes`, the space on
disk alone, `files` its `file_count` and `paths` its `path_count`. A
value whose figure is null comes after every value that has one; under
`size` that is a value to which no path adds, and under `paths` there
is none. Values equal in it, and those null in it, are ordered by
value, comparing bytes, the null value last. `group_limit` is applied
after the order is settled.

## group_figures

Under `record`, every storage uses the `subtree` rule of
`PathGroup` with its paths' last refreshes, and no stored totals are
used, so `pricing` is null and no value has a known cost, and no
inventory is read. Under `all`, a Filesystem's inventory in use is read
and a Bucket's is not (`PathGroup`). Path counts and
`PathGroupValue.attributes` are the same under either word.

## group_unfiltered_keys

The group of each key of `group_by` leaves out every
condition at the top level of `filter.query` that reads that tag key
alone, however it is written: `env:prod`, `direct:env:prod`,
`-env:tmp`, `env:prod*`, `env:*`, `-env:*`, `env:>2`, `env:1..10` or
`(env:prod OR direct:env:dev)`. Parentheses around conditions joined
by `AND` change nothing: `(env:prod team:core)` is `env:prod team:core`,
at any depth. A condition that reads anything else too, as
`(env:prod OR team:core)` or `-(env:prod team:core)`, stays. A path that fails the
conditions of two keys counts in neither group. Conditions on the key
that cannot all hold, as `env:prod env:dev`, leave no items and no
other group any path, and leave this key's group the paths the other
conditions keep.

## group_columns

`group_by` names one other key, the key of the rows, and
may name this key too. Any other `group_by` is `INVALID_REQUEST` with
the field `group_columns`, and so is `group_columns` without `group_by`.

Each value of the key of the rows has its paths grouped again by the
effective value of this key, in `PathGroupValue.columns`. That group
follows the rules of `PathGroup`, `group_sort` and `group_attributes`
over those paths alone. It holds at most `group_limit` values and never
more than 50; its `total_values` counts them all.

A table of two keys reads its rows from the group of the key of the
rows, its cells from each row's `columns`, and the totals of its
columns from the group of this key, when `group_by` names it. Under
`group_unfiltered_keys`, each of those two groups leaves out only its
own key's condition, so a column's total can differ from the sum of its
cells. This key keeps its condition when `group_by` does not name it.

## summary

With `summary` in `include`, `PathQueryResult.summary` is
the figures of every matching path as one value of `PathGroup` that
all of them have: its rules, `group_figures` and `group_attributes`
apply, so each object counts once and each path's attributes once.
On `partition` it counts every object inside the matching paths,
a registered path the filter does not match included unless a tag
condition leaves it out ([*Count everything inside a match
once*](PathGroup.md#count-everything-inside-a-match-once)).
`path_count` is `total`. `basis` and `storages` are those of such a
group, so each storage's `pricing` is beside the cost. Under `group_unfiltered_keys`, a path that
counts only in the group of its key is left out. A request with
`group_attributes` or `group_figures` but neither `group_by` nor
`summary` is `INVALID_REQUEST`, with that member as the field.

## facets

`facets` names 1 to 32 unique attribute keys (`Key`) to count across the
matching paths. It is required when `include` contains `facets` and
refused with `INVALID_REQUEST` (field `facets`) otherwise. `facet_limit`
(1 to 500, default 50) is allowed only when `include` contains `facets`
and refused with `INVALID_REQUEST` (field `facet_limit`) otherwise.

For each requested key, Varve counts distinct matching paths per typed
value bucket (`PathAttributeFacet`):

- Scalar strings and string-array members share string buckets.
- Numbers and booleans stay in distinct buckets from same-spelled
  strings (for example, number `137` and string `"137"`, or boolean
  `true` and string `"true"`, are separate buckets).
- A path whose value for the key is a string array contributes once to
  each member's bucket, so bucket counts for one key are overlapping.
- Buckets are ordered by `path_count` descending and then by canonical
  value ascending. At most `facet_limit` buckets are returned;
  `truncated` is true when more distinct value buckets exist.

`PathQueryResult.facets` contains one entry per requested key in request
order, with empty `buckets` and `truncated: false` when no matching path
carries the key. `group_unfiltered_keys` applies only to `group_by`, not
to `facets`.
