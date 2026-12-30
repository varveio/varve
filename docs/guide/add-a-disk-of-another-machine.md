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
the disk writes a marker, `.varveio-fs`, at the top of the mount, and never
replaces a file there. From then on Varve reads the disk only where it finds
that marker: when you restore or attach the disk again, mount it at the same path.

On the machine with the disk, run
`varve storage add /workspace --machine sandbox --slug scratch --write-marker`.

`varve storage show scratch` then says `Marker: required`. Without
`--write-marker`, Varve cannot tell the disk from the empty folder that is left
when it is not mounted.

To leave `--machine` out there, set `VARVE_MACHINE=sandbox`. See the
[environment reference](../reference/environment.md). For who reads the disk
from now on, see [Machines](../concepts/storage.md#machines).

## 3. List the disk

Listing the disk saves every file name and size on it, and nothing of their
contents. It reads only this disk, writes the listing to a temporary folder
that it then removes, and sends it to the server. Set `TMPDIR` (`TMP` on
Windows) to a folder on another disk: Varve refuses a temporary folder on this
disk's mount or device. The listing itself can take
[at most 1 GiB](known-limits.md#a-listing-over-1-gib-made-on-another-machine).
The server keeps its copy in the record and puts it in use, which updates the
disk's registered paths. It deletes older listings sent for the disk, by the
disk's [retention setting](../concepts/inventories.md#how-many-listings-varve-keeps).

On the machine with the disk, run `varve inventory create scratch`.

Varve first checks that `/workspace` is still the top of its mount and holds
the marker of `scratch`. When it does not, Varve lists nothing and keeps the
listing in use. Run the command again whenever you want newer sizes,
for example before the sandbox is removed. `varve refresh scratch:` does the
same.

## 4. Measure a folder

On the machine with the disk, `varve register scratch:atlas` takes the
folder's first size there, and `varve refresh scratch:atlas` reads it again,
as for a disk of the server's machine. Each reads only that folder. Once
the disk's listing is in use, a refresh also writes the folder into it.
`varve ls` and `varve du` then read the new contents, and a folder that is
not registered can be refreshed too
([Known limits](known-limits.md#a-refresh-does-not-update-every-inventory)).

If you added the disk without `--write-marker`, Varve knows a missing disk
only by its missing files. A refresh then removes files from the listing when
the folder at `/workspace` holds a file of its own, or over 1,000 folders at
its top and no file among the first 1,000. A marker prevents both. See
[A disk that reads as empty](../concepts/inventories.md#a-disk-that-reads-as-empty).

## Replace the disk

When a new disk takes the place of the old one for good, Varve refuses it:
it has no marker, and Varve never marks another disk by itself. Mount it at the same
path, then on that machine:

1. Run `varve storage show scratch` and copy the ID on its `ID:` line.
2. Write that ID, alone on one line, into the file `/workspace/.varveio-fs`.
3. Run `varve storage add /workspace --machine sandbox`, then `varve inventory create scratch`.

## Check it worked

Run `varve storage show scratch` from any client. The `Machine:` line names
`sandbox` and the `Path:` line shows `/workspace`.

On the machine with the disk, `varve show /workspace/atlas` finds the folder
through the marker, as `varve show scratch:atlas` does.

From any client, `varve inventory list scratch` shows the inventory, with
`client` under `ORIGIN`. `varve du scratch:` reads its sizes, also after the
sandbox is gone.

## Next

- [Inventories](../concepts/inventories.md)
- [Listings sent to a server](../concepts/sent-listings.md)
- [Import a listing](import-a-listing.md)
