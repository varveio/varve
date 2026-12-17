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

A new path then gets a first observation of that path alone, unless
`refresh` is false: from the inventory in use when it lists the
path, otherwise from a live reading of at most five seconds where
the storage can be read live. A path of a Bucket whose listing in
use is of the whole Bucket, and that the stored figures of the path,
or of a registered path above it, count more than 1,000,000 files
under (*Stored figures* in spec/api/getUsage.md), gets none and is
read in no way: the next inventory count (`buildFigures`) measures it.
A path with no such stored figures, as before the first count, or
under an imported listing of one prefix, which no count reads, is
read as any other. The write is
committed first and does not depend on the reading; `refresh` in the
answer says what happened.
