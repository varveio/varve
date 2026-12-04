# PathSort: rules

`path` orders by storage ID and then by
path, comparing bytes, in a search as in every other request
(`PathQuery.sort` gives the order of a search that names none).
`size_bytes` and `last_modified_at` use the entry of a `file` or
`object` and the subtree of any other kind; `file_count` is 1 for a
`file` or `object` and the subtree's count for any other kind. A
path with no value for the field sorts last in either direction,
and a `size_bytes` that is null is no value.
Paths equal in the field are ordered by storage ID and then by
path, ascending in either direction. The order is settled before
`limit` and `cursor` are applied. `allocated_bytes` uses the
observation's space on disk as `size_bytes` uses its length: a
path of a Bucket, which takes no space on disk, has no value, nor
has a path of a Filesystem whose space on disk is null.
`shown_bytes` uses the figure a path is shown by: the space on
disk for a path of a Filesystem, with no value where it is null,
and the length for a path of a Bucket.
There is no `issue` here. An issue is what a listing met at an
entry (`Entry.issue`), and a registered path has no such member
and nothing in the record it could be worked out from; only
`EntrySort` orders by it.
