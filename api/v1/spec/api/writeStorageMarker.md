# writeStorageMarker: rules

The checks come in this order, and the first that fails decides the
answer:

1. A Bucket is refused with `INVALID_REQUEST`.
2. A Filesystem of another machine is refused with
   `ON_OTHER_MACHINE`, before anything on the server's disks is
   looked at.
3. The Filesystem's recorded path must be the top of a mount
   now; otherwise `STORAGE_UNREACHABLE` with the reason
   `not_a_mount`.
4. The marker there decides the rest, by the table in
   `addStorage`. The Filesystem's own marker: the answer is
   `present`, nothing is written to the disk, and the Filesystem
   requires its marker from then on, which writes
   `marker_required: true` in the record when it was false.
   Another Filesystem's, an unknown ID or an unreadable file:
   `MARKER_CONFLICT` with that
   reason. No marker, on a Filesystem that requires none: the
   file is created, and the answer is `written`. No marker, on a
   Filesystem that requires its own: `STORAGE_UNREACHABLE` with
   the reason `marker_missing`, unless `force` is true, which
   creates the file on the caller's word that the disk mounted
   there is the Filesystem's.
5. If a file would be created and the volume mounted there has an
   ID that is not the Filesystem's recorded `volume_id`, the
   answer is `INVALID_REQUEST`, with `force` too, and nothing is
   written. The message names both volumes. A disk that replaces
   the recorded one is given its marker by hand, and added again
   at the same path.
6. A file that cannot be created is `MARKER_CONFLICT` with the
   reason `not_writable`, and the Filesystem is left as it was.
