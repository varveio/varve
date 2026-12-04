# UsageAddress: rules

`path` is
the exact path, which every other operation accepts. Where the
bytes are not valid UTF-8 no string holds them exactly: `path`
is then null, never a string with U+FFFD in it, and `raw_key`
has the bytes. `display_name` is for showing and is never sent
back: a client makes a link or a request from `path` alone, and
makes none for a row whose `path` is null. Where rows are put in
the order of their paths, or rows equal in a figure are, the
bytes compared are the path's, and the raw bytes where `path` is
null, as `EntrySort` compares names.
