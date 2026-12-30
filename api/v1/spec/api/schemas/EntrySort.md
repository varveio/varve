# EntrySort: rules

`name` compares the bytes of the
entries' names, the raw bytes where `path` is null. `kind` follows
the order of `EntryKind`'s list. `file_size`, the length
(`size_bytes`), and `modified` (`last_modified_at`) use the entry of
a `file` or `object` and the subtree of any other kind; `files` is
1 for a `file` or `object` and the subtree's `file_count` for any
other kind. An entry with no value for the field sorts last in
either direction, and a length that is null is no value. Entries
equal in the field are ordered as `name` orders them, ascending in
either direction.
`on_disk` uses the space on disk (`allocated_bytes`) as
`file_size` uses the length: an entry of a Bucket, which takes no
space on disk, has no value, nor has an entry of a Filesystem whose
space on disk is null. `size` uses the figure an entry is shown by:
the space on disk in a machine's Filesystem, with no value where it is
null, and the length in a Bucket and in a Filesystem of no machine
(`Storage.filesystem` is null), whose listings record no space on disk.
`registered` is `registration.registered_at`: an
entry that is no registered path has no value. `issue` follows
the order of `EntryIssue`'s list: an entry with no issue has no
value.

`tags` orders by the tags that apply at the entry's address, its
`effective_tags`, inherited ones included. Each entry's tags are
taken as pairs of key and value, in the order of the keys,
comparing bytes. Two entries are compared pair by pair from the
first: the key, and when the keys are equal the value, comparing
bytes. Where every pair of one entry equals the pair at the same
place of the other, the entry with fewer pairs is before the
other. An entry that no tag applies to has no value for the
field, and sorts last in either direction as an entry with no
value does under every other choice. Entries with the same tags
are ordered as `name` orders them, ascending in either
direction. The source of a tag (`inherited`, `inherited_from`)
is not compared.
`GET /storage/work/entries?sort=tags` lists `owner=ana`, then
`owner=ana project=atlas`, then `owner=bo`, then
`project=atlas`, then the entries with no tag; with
`direction=desc` the four are the other way round and the
entries with no tag are last all the same.

The words are those of a query's fields (`PathFilter.query`). A
response's name for a figure (`size_bytes`, `allocated_bytes`,
`shown_bytes`, `file_count`, `last_modified_at`, `registered_at`)
is `INVALID_REQUEST` with `details.field` `sort`, naming the word
to write: `sort: size_bytes is the response's name; write
file_size`.
