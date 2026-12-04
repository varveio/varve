# RecordLocation: rules

A `StoragePath`: the client
placed its folder in a storage itself. A `MachineScope` with a
`path`: a folder of a machine, which the server places by the
one rule there is (*Placing a machine's path*,
`FilesystemSettings`); one without `path` names no folder and is
`INVALID_REQUEST` with `details.field` `location`. `unplaced`,
with why the client could place nothing. Or a folder of the
record's own machine, for a client that is on that machine and
has not read its ID: the members of a `MachineScope` with the
one character `-` for `id`, which names the record's own
machine as it does in a path (`MachineOrOwnParam`), so that
`{"id":"-","path":"/work/runs"}` is placed in the one read, by
the same rule, with no read before it. On a record that has no
machine it is placed nowhere and is no error, as the view
answers a home with no record: `here.state` is
`outside_recorded_filesystem`.

## Related rules

- [Placing a machine's path](FilesystemSettings.md)
