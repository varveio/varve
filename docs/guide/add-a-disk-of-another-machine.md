# Add a disk of another machine

Record a disk that the server's machine cannot reach, such as the mount of a
sandbox or a container, from the machine that has it.

## Before you begin

Run a server for the record outside that machine. See [Serve a record](serve-a-record.md).
On the machine with the disk, point Varve at the server, as
[Connect to a server](connect-to-a-server.md) shows. The server's token
lets whoever holds it read and change the whole record, not only this
disk: give it only to a machine you trust with the record.

The disk must be mounted there. Varve adds it by the top of its mount, such
as `/workspace`, and never by a folder inside it.

Type the path as that machine spells it, whatever system the server runs on.

| Disk | Top of its mount |
| --- | --- |
| Linux | `/workspace` |
| Windows drive | `D:\` |
| Windows network share | `\\server\share` |
| Mac boot disk | `/System/Volumes/Data` |

The disks of one machine have either all Windows paths or none.

## 1. Name the machine

From any client of the server, run `varve machine add sandbox`, with your
own name for the machine in place of `sandbox`. Varve records the machine
and reads nothing. The machine the server runs on stays the record's own.

## 2. Add the disk from that machine

The server records the disk and reads none of it. Varve on the machine with
the disk checks that the path is the top of a mount, reads the boot volume
group on a Mac boot disk, and with `--write-marker` writes `.varveio-fs`
at the top of the mount without replacing any file. Varve recognizes the disk
by that marker at that path: when you restore or attach the disk again,
mount it at the same path.

On the machine with the disk, run
`varve storage add /workspace --machine sandbox --slug scratch --write-marker`.

Because the server cannot reach the disk, live reads of `scratch` are refused.
To read sizes from it, make a listing on that machine and import it. See
[Import a listing](import-a-listing.md).

## Check it worked

Run `varve storage show scratch` from any client. The `Machine:` line names
`sandbox` and the `Path:` line shows `/workspace`.

On the machine with the disk, after you register a folder such as
`scratch:atlas`, `varve show /workspace/atlas` finds the folder through the
marker, as `varve show scratch:atlas` does.

## Next

- [Import a listing](import-a-listing.md)
- [Inventories](../concepts/inventories.md)
- [Storage](../concepts/storage.md#machines)
