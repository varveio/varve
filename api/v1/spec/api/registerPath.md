# registerPath: rules

Registering a path on a Filesystem that this machine can read looks
at the path itself on the disk, whatever `refresh` says. It reads
no contents and measures nothing, and it settles two things. A path
that is a symbolic link, or that has one among its components
inside the storage, is refused with `INVALID_PATH`; a link above
the storage's root is no part of the path. And on a Filesystem that
ignores case the path is stored in the spelling the disk returns
when it exists, so one folder is one registered path: a request
that spells a registered folder another way is a repeat, and the
answer carries the stored spelling. The look is what tells such a
repeat from a new path, so a request that turns out to be a repeat
may have been looked at too. Every operation that registers
a path does the same: this one, `updatePath`, `applyPathBatch` and
`relinkPath`. A Bucket, and a Filesystem that cannot be read from
here, get neither.

A new path of a Bucket whose stored totals are complete (*Stored
totals* in spec/api/getUsage.md) gets its stored totals in the write
that registers it, whatever `refresh` says. Before the write, the keys
at or under it are read from the inventory in use. That alone may leave
unknown the newest modification time of the nearest registered path
above it that has own totals. The keys at or under that path are then
read too, if it holds at most 1,000,000 objects. The read takes as long as those keys
take, whatever their number. A request canceled while it reads
registers nothing.

Where the read cannot be made, or cannot keep the figures exact, the
path is registered with no stored totals, and the figures of every
other path stay complete (`analyzeInventory`, *When stored totals are
cleared*). Every operation that registers a path does the same;
`applyPathBatch` reads each new path in the items' order. Where an
earlier item took files from the path above that a later item also
holds, the later path can be left with no stored totals of its own; an
inventory analysis gives it them.

A new path then gets a first observation of that path alone, unless
`refresh` is false: from the inventory in use when it lists the
path, whatever the files under it, otherwise from a live reading of
at most five seconds where the storage can be read live. The write
is committed first and does not depend on the reading; `refresh` in
the answer says what happened.
