# FilesystemSettings: rules

**Placing a machine's path.** Wherever an absolute path on a
machine has to become a Filesystem and a path inside it (the
folder `addStorage` is given, `MachineScope.path`, a target
the command line reads as a local path or as `machine:/path`),
these steps do it, in this order:

1. *Spelling.* On a Windows machine `\` and `/` both separate components,
   a drive letter is read in either case, and a network path's
   server and share are read in either case, so `C:\data\x`,
   `c:/data/x` and `C:/data/x` are one path. Elsewhere the path
   is taken as written. Empty components and a separator at the
   end are dropped everywhere.
2. *What a Filesystem holds.* A Filesystem holds the paths at
   or under its `path`. One that has a `boot_volume_group`, a
   Mac's boot disk, also holds the paths at or under the
   `machine_path` of each of its firmlinks, which are not under
   its `path` as text. Both are compared with the path by whole
   components, as step 1 spells them.
3. *Containment.* The path belongs to the Filesystem of the
   machine that holds it, and when several do, to the one that
   holds it deepest: by the `path` or the `machine_path` of the
   most components, and by a `path` when the two are equal. So
   with a second disk mounted at `/Users/dana/data`, the path
   `/Users/dana/data/lab` is `lab` on that disk, although the
   boot disk's firmlink `/Users` is above it. What is left after
   a `path` is the path inside the Filesystem. What is left
   after a firmlink's `machine_path` follows that firmlink's
   `filesystem_path`: `/Users/dana/atlas` is `Users/dana/atlas`
   on the boot disk. The components are joined by `/` on every
   platform; nothing left after a `path` is the root.

`addStorage` first finds the mount that holds the folder, from
the mount table. The Filesystem is that mount and no other, and
the steps then give the path inside it, with that mount standing
for a Filesystem when none is recorded there yet. For a
Filesystem of another machine, `addStorage` reads no mount table:
the path it is given is the top of the mount, and it takes that path
only in the forms of [*The path on another machine*](../addStorage.md#the-path-on-another-machine). Every other
caller places the path among the Filesystems the machine has
recorded, and a path that none of them holds belongs to no
Filesystem.
