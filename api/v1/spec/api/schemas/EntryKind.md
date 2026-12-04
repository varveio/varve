# EntryKind: rules

A key that is an object and also a prefix of
other keys (`a/` beside `a/b`) is one entry, `object_and_prefix`:
never two entries at one path, and the object is not listed again
inside its own prefix. Its `entry` is the object's, from an
inventory and from a live listing alike. Its `subtree` is set
only where an inventory supplies the totals: it is null in a
live listing that saw both the object and keys under it, as in
every entry of a live page (`Entry.subtree`). A live listing
reads one level and lists such a key as `prefix` when that level
did not show it the object.
