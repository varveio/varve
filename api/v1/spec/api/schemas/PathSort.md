# PathSort: rules

`sort` names a field as [`PathFilter.query`](PathFilter.md#query) does:
a built-in word, `KEY` for a tag, `@KEY` for an attribute, or `"KEY"`
for a tag whose key is a reserved word, as `"size"`. A reserved word
names the built-in. The table of the query's fields says which member
of the response each word refers to.

| `sort` | Orders by |
|---|---|
| `path` | storage ID and then path, comparing bytes |
| `size` | the figure a path is shown by: the space on disk for a path of a machine's Filesystem, with no value where it is null, and the length for a path of a Bucket or of a Filesystem of no machine (`Storage.filesystem` is null), whose listings record no space on disk |
| `file_size` | the sum of lengths: the entry's for a `file` or `object`, the subtree's for any other kind; a null one is no value |
| `on_disk` | the observation's space on disk as `file_size` uses its length: a path of a Bucket, which takes no space on disk, has no value, nor has a path of a Filesystem whose space on disk is null |
| `files` | 1 for a `file` or `object`, the subtree's count for any other kind |
| `modified` | the newest modification: the entry's for a `file` or `object`, the subtree's for any other kind |
| `registered` | when the path was registered |
| `refreshed` | when the path was last refreshed |

A tag orders by its effective value and an attribute by
its value on the path. Values that are, or for a tag read as, a number
come first, by value; the rest follow, comparing bytes; a boolean
orders as the text `true` or `false`, and a string-array attribute
orders by its lexicographically smallest member (`min(value)`,
comparing bytes) in both ascending and descending directions. Two values
equal as numbers, as `1` and `1.0`, are ordered by their bytes.
`direct:KEY` is not a sort.

A path with no value for the field sorts last in either direction.
Paths equal in the field are ordered by storage ID and then by
path, ascending in either direction. The order is settled before
`limit` and `cursor` are applied, and a cursor continues only the
order that issued it.

Any other text is `INVALID_REQUEST` with the field `sort`: `refresh`,
`direct`, `cost`, `is` and `has` order nothing; `ext` is a file's field,
so `"ext"` orders by the tag `ext`; and the response's
names `shown_bytes`, `size_bytes`, `allocated_bytes`, `file_count`,
`last_modified_at`, `registered_at` and `observed_at`, and `file-size`
and `on-disk`, are refused with the word to write instead, as in a query.

There is no `issue` here. An issue is what a listing met at an
entry (`Entry.issue`), and a registered path has no such member
and nothing in the record it could be worked out from; only
`EntrySort` orders by it.
