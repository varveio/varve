# The record

The record is what Varve knows about the places you added and the paths
you registered. It gives you a place to keep those addresses, what you
wrote about them and what Varve last measured.

## How it works

Varve keeps the record in one home folder on the machine that holds it.
The default is `~/.varveio`, or `%USERPROFILE%\.varveio` on Windows.
That folder holds the database and the listings Varve keeps.

Each home has its own entries. Local commands in different terminals see
the same changes when they use the same home. If you share the record
through `varve serve`, clients connected to that server see those changes
too. See [The server](server.md).

Commands that only read can use a home whose folders you cannot write, such
as a read-only mount. There, `varve serve --read-only` needs
`db/varve.db-wal` and `db/varve.db-shm` beside the record already.

Mount the whole home, and not from a network share. On Linux, Varve
refuses a database file mounted alone into a folder it cannot write.
See [A record in a folder Varve cannot write](../guide/known-limits.md#a-record-in-a-folder-varve-cannot-write).

## Example

To try a guide's example, open a new local shell in a new, empty folder.
Clear any server endpoint and set `VARVE_HOME` to a folder for this one
practice record.

<!-- example: seed=empty -->
```sh
unset VARVE_ENDPOINT
export VARVE_HOME="$PWD/varve-record"
```

Check the home before adding any sample entries. The `Record:` line should
name the practice folder, and the counts should start at zero.

<!-- example: continue -->
```console
$ varve status
Record:   …/varve-record
Machine:  none yet
Here:     not in a recorded Filesystem
Record contains 0 Filesystems, 0 Buckets, 0 registered paths
To see this machine's disks, run varve machine mounts.
```

Run the example in that shell. When you finish, stop any Varve process
using the practice record and close the shell to return to your usual settings.

Discarding the `varve-record` folder deletes all entries and all listings
kept in that practice record. If you used your usual record for an
example, remove individual entries instead. See
[Remove something from the record](../guide/remove-from-the-record.md).

## What it does not do

The record holds information about your files and objects. The files
and objects stay in storage. Adding storage keeps the address in the
record. Writing a disk marker is a separate, explicit operation.
See [Mark a disk](../guide/mark-a-disk.md).

## Related

- [Storage](storage.md)
- [Back up the record](../guide/backup.md)
