# PathFilter: rules

## under_path

This selects and is
not the *above* rule of spec/api/wire-rules.md. It is given
with exactly one entry in `storage_ids`, or with none. With
one, it is a path of that storage, and one the storage
cannot hold is `INVALID_PATH`. With none, it is asked of
every storage the rest of the filter leaves:
`{"filter":{"under_path":"atlas"}}` matches the paths at
`atlas` and under it by whole components, `atlas/runs` in a
Filesystem and `atlas/runs/` in a Bucket, and never
`atlas-old` or `atlas-old/`. A storage
that cannot hold the path has nothing under it and matches
nothing, which is no error. With more than one entry in
`storage_ids` it is `INVALID_REQUEST` with the field
`filter.under_path`. Without `storage_ids` it is
experimental.

## Related rules

- [Above and under](../wire-rules.md#above-and-under)
