# Known limits

If a command has already stopped, look up its message in [Troubleshooting](troubleshooting.md).

## Other accounts can have write access to a record home

Varve can open an existing record home that another account can write.
Keep the home private, including on Windows. Before changing permissions,
check the folders and their parents as described in the [security policy](../../SECURITY.md#known-limits).

## Replacing an open record

A program that replaces a database while Varve opens it can change which
file Varve uses. Stop commands and servers using the home before replacing it.
[Restore the record](restore.md).

## A record in a folder Varve cannot write

If `db/varve.db` is mounted without its folder, Varve can miss changes
still in `db/varve.db-wal`. On Linux, Varve refuses the file if it cannot
write the folder. In a writable folder, as with a container's single-file
mount, Varve can show old figures without an error.

A network share's locks can miss another machine's write and show mixed
figures. Mount the record's folder, not the file, from a local disk.

## A SQLite file beside a refused database

Varve can report `it is not a record this binary can open` if another
program's database occupies `db/varve.db`. When Varve checks its write-ahead
log, SQLite can create `varve.db-shm` beside the database before Varve
refuses it. Keep other databases outside the record home. [Security policy](../../SECURITY.md#known-limits).

## Letter case counts for a path not on this disk

Varve takes letter case from the disk. A missing part, or a `slug:path`
through a server, keeps yours.

## A live read waits on a mount

A mount that stops answering can hold up a live disk read. On `ls --live`
or a live refresh of a registered folder, `--max-duration` stops a wait for
the mount to open, not a stall partway through. On live `du` and `patterns`,
it limits the listing once the walk starts.

## A mount changes while a listing starts

Varve checks a disk before a server or client lists it whole.
On a server, a mount changed in between can be read in its place.
A client refuses to list another disk than the one it checked, where the
device, folder and volume IDs tell the two apart.
List disks whose mount points and parent folders you trust.

## A client runs out of memory reading a response

The client reads a successful response in full. Point `--endpoint` at a
trusted server. [Security policy](../../SECURITY.md#known-limits).

## A refresh does not update every inventory

A refresh of a folder updates the inventory in use only when
`varve inventory show ID` prints `Refreshable: yes`. A listing of one folder, or
one kept `in place`, never does. For one that does, refresh the root first.
[Refresh](../concepts/refresh.md#when-the-inventory-also-changes).

## A listing over 1 GiB made on another machine

A command on another machine than the server's sends at most 1 GiB of listing
files. For a larger listing, `inventory create` and `refresh` of the root stop
with `this server takes at most 1.0 GiB from this client`.

List the storage with `varve swath list` instead, and copy the listing's folder
to the server's machine. Then run `varve inventory import` there, with the
server's socket or named pipe as the endpoint.
[Listings sent to a server](../concepts/sent-listings.md).

## A server listens only on its own machine

A non-loopback listen address gives `varve listens on this machine only`.
To connect from elsewhere, forward its loopback port through SSH.
[Connect to a server](connect-to-a-server.md).
Or [publish read-only](serve-behind-a-proxy.md).

## A stored measurement can be incomplete

Check `Coverage` before using a stored measurement. For a full read,
use `--require-full` and check the exit status.
[Troubleshoot an incomplete refresh](troubleshooting.md#the-scheduled-refresh-could-not-read-the-path-in-full).

## macOS keeps some folders private

Privacy protection can close folders such as `~/Library/Mail` to a
terminal. Varve counts them as unread.
[Troubleshooting](troubleshooting.md#note--entries-could-not-be-read-permission-denied).

## Online-only files can show zero space on disk

A synced file can retain its length after the sync tool removes its local
copy. Run `varve ls --live -o wide` to compare `ON DISK` with `SIZE`.
Reading the folder's names can use the network.

## Space on disk can be unknown

Read a dash in a size column as unknown. On a deduplicated volume,
check reclaimable space separately before deleting files.
[Size and space on disk](../concepts/sizes.md).

## Too many files have several names

`the listing is readable, but this read reached its limit on files with several names`

Varve limits how many hard-linked files it remembers. A refresh can end
early, and a size report or `varve patterns` can stop without totals. For a disk usage
report, try a smaller folder.

## The listing table omits tags

Use `varve find --tag KEY=VALUE` to find registered paths with a tag.
[Find registered paths](find-paths.md).

## File-name patterns of a disk need sizes

A listing of names alone cannot supply the sizes for `varve patterns`.
On a local disk with live listing on, use `patterns --live`. For offline reads, use a listing with file measurements.
[Patterns reference](../reference/cli/patterns.md).

## Bind mounts can repeat entries

Varve recognizes mount changes by device. A bind mount on the same
device can lead the walk back into a folder it already counted.
Compare totals on trees without mount cycles.

## A new hard link can inflate a parent folder's total

Refreshing one folder after a file gains a link in another folder can
leave the listing counting both names. List the whole disk again to
update both entries. [List a whole storage](list-a-storage.md).

## A folder refresh can read the whole inventory

To update totals above a folder, Varve may need to reread an incomplete
listing. On a registered path, give the live refresh a time limit to
update only the path measurements. [Refresh](../concepts/refresh.md).

## A refresh inside a folder can shrink the folder's total

After a limited or truncated refresh of a registered folder, a complete
live refresh of a registered path inside it can update the inventory in use.
The folder then takes its figure from the inventory and loses what its own
refresh found. Refresh the folder again, or [list the storage](list-a-storage.md).

## A new path of a Bucket can wait for an analysis

Registering a path in an analyzed Bucket reads the inventory under it.
The path gets no stored totals when Varve cannot read the inventory, or when
the folder above holds over 1,000,000 objects and its newest file is in
the path. `find --group-by` counts its files under the folder above
until `varve inventory analyze`. [analyzeInventory rules](../../api/v1/spec/api/analyzeInventory.md#when-stored-totals-are-cleared).

## An inventory grows as folders change

When a refresh updates an inventory, it writes new listing parts and a
manifest. Earlier parts stay on disk until Varve removes that inventory.
A new whole-storage listing starts with its own files.
[Inventory retention](../concepts/inventories.md#how-many-listings-varve-keeps).

## A report cannot privately select another listing

When reading an inventory, `ls`, `du` and `patterns` use the storage's shared selection. Switching for a
comparison changes what other readers see. Agree on a time and restore
the original selection afterwards. [Compare two inventories](compare-inventories.md).

## An unmeasured path shows a cost of zero

`show` can print `$0` beside `Path measured: never`. Check the inventory's
scope before treating that amount as the cost of the path.
[The source of a figure](../concepts/source-of-a-figure.md).

## Varve imports only Swath listings

If you have a native AWS S3 Inventory report, make a new listing with
Swath. To save a listing of one folder, list it with Swath and import it.
[Import a listing](import-a-listing.md).

## An import address has an empty or dotted part

No part of an import address can be empty, `.` or `..`, as in
`s3://example-inventories/archive//`. Varve refuses such an address as holding
no listing, and asks the store nothing. Put the listing at a prefix without such
a part, and import that.
[Address rules](../../api/v1/spec/api/commitInventory.md#what-a-client-may-name).

## Two services have the same S3 bucket name

If a listing gives neither an AWS partition nor an endpoint, Varve
matches by bucket name and prints `it was matched to BUCKET by name`.
Check its source against the address from `varve storage show SLUG`.
[Import matching rules](../../api/v1/spec/api/commitInventory.md#a-listing-of-an-s3-bucket).

## Windows arm64 lacks a native CI run

CI runs native Go checks on Linux, macOS and Windows amd64. For a
Windows build with native checks, use the amd64 archive on an amd64 PC.
[Install Varve](install.md).

## Browser setup on a Mac can preselect an SD card

To leave out a card in a built-in reader, untick its volume in the
browser's setup before adding disks.

## Windows drive listings can miss files

Start with an unlocked local NTFS volume. Network shares and substituted
drive letters can give incomplete figures. Check the listing's coverage.

## Small files can differ from Windows' space figures

A file small enough to fit in the NTFS file table can show a few bytes
on disk where Windows shows none. [Size and space on disk](../concepts/sizes.md).

## Windows tables have missing characters

Older console fonts can leave gaps in Unicode tables. Use Windows Terminal.

## A printed command needs PowerShell

Paste a command printed by Varve into PowerShell. For a path you cannot type as printed,
[retrieve its shell spelling](troubleshooting.md#note-1-path-cannot-be-typed-as-printed).

## The backup and restore scripts use a POSIX shell

On Windows, stop Varve and copy the whole record home to a new private
folder. To check a restore, point `VARVE_HOME` at a separate copy and read a
known path and listing before replacing the live home. Listings kept
`in place` must still be at their recorded locations.
[Back up the record](backup.md).

## A removable disk refuses a marker

With `warning: the marker was not written`, the disk can still be in the
record. Use a mount writable only by your account before trying again.
[Mark a disk](mark-a-disk.md).

## A Bucket gives no live folder total

S3 directory buckets and Azure containers whose namespace Varve cannot determine, without `--azure-assume-flat`,
also refuse `inventory create`. For folder totals, [import a listing](import-a-listing.md) that covers the prefix.

See [Buckets you can read live](see-sizes.md#buckets-you-can-read-live).
For an Azure namespace refusal, see [Troubleshoot Azure listing](troubleshooting.md#varve-cannot-list-).

## A live R2 total lists every folder

On R2, a live `du` or `patterns` lists each folder separately and fails
on a folder over about 190,000 objects.

## An R2 listing is missing keys

If you listed through a custom alias, add the bucket again with a different
slug and your R2 account's S3 endpoint. List the bucket using the new slug.
[Add a bucket at an S3-compatible store](add-an-s3-compatible-bucket.md).

## R2 prefix measurements can be newer than the inventory

On R2 a live prefix refresh updates path measurements only. For new
figures in inventory reports, list the Bucket again.
[Refresh](../concepts/refresh.md).

## An older release refuses a storage setting

If Varve does not know the Bucket's provider or a setting, check your
release with `varve version`. To list the Bucket or edit its settings, use
the release that added it. [Install Varve](install.md).

## Provider prices can differ from estimates

Check the signs beside a cost before using it to predict savings.
[Cost estimates](../concepts/cost-estimates.md#the-signs-beside-an-amount).
