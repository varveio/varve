# Inventories

An inventory is a dated listing of a disk or Bucket. It holds the file
names or object keys that Varve can use to answer questions about
size without measuring the storage again.

## How it works

A storage can have several inventories and use at most one at a time.
Everyone reading from the inventory sees that selection. See
[The source of a figure](source-of-a-figure.md).

When a listing goes into use, Varve uses it to update eligible registered paths.
For the effect of one unread folder on a whole-disk listing, see
[Lower bounds and unknown figures](sizes.md#lower-bounds-and-unknown-figures).

### Who made the listing

`varve inventory show ID` answers on its `Origin` line, and
`varve inventory list` in its `ORIGIN` column.

| Origin | Who made the listing | What it covers |
| --- | --- | --- |
| `server` | The server, or your own command when it uses no server | The whole disk or Bucket |
| `client` | A command that read the storage itself and [sent the listing](sent-listings.md) | The whole disk or Bucket |
| `imported` | Someone earlier. You imported a listing that existed already | The whole disk or Bucket, or a single folder or prefix |

An inventory with the origin `server` is called *managed*. You can put an
imported listing of one folder in use on its own.

### Where the files are

The `Files kept` line of `varve inventory show ID` says who keeps the
listing's files. `Location` says where they are.

| Files kept | Which listings | Who deletes the files |
| --- | --- | --- |
| `in record` | Every listing Varve made, and its copy of each listing sent or imported from a folder | Varve, with the inventory or its storage |
| `in place` | A listing imported from a cloud address | You. Varve only reads them, so keep them there unchanged |

A record can also hold a listing kept `in place` in a folder. Keep that folder too.

The `Refreshable` line says whether a refresh of one folder can
[update the inventory](refresh.md#when-the-inventory-also-changes).

### How many listings Varve keeps

When a new whole-storage listing goes into use, Varve can delete older ones
without prompting. A deleted ID no longer works. An empty listing never
replaces one with files unless you run `varve inventory use ID`. Nor does a
refresh of one folder empty a listing, or remove any file from it once the
whole storage [reads as empty](#a-disk-that-reads-as-empty).

- After a listing of origin `server`, it deletes older ones of origin `server` or `client`.
- After one of origin `client`, it deletes older ones of that origin alone.

| Retention setting | Which of those listings Varve keeps |
| --- | --- |
| `latest` | The new listing alone |
| `two` (default) | The new listing plus the one it replaced |
| `all` | All of them |

With `all`, listings take space in the record until you delete them.

`latest` and `two` never delete an imported listing, but a separate cap can.
It keeps at most eight unused copies of origin `client`, and eight of origin
`imported`. The cap leaves out listings kept `in place`.

The command that made or sent the listing prints the IDs it deleted, except with `-o tsv`.

Changing the setting or switching between listings deletes nothing. See the
[retention rules](../../api/v1/spec/api/schemas/Storage.md#inventory_retention).

### A disk that reads as empty

A disk that is not mounted, or a new one in its place, reads as empty. Before
a refresh removes files, Varve looks for one file from the top of the disk.
A folder it may not read counts as holding none, and the refusal names it.
Folders that systems make at the top of a disk by themselves do not count.
Nor do they count in a listing of the whole disk, which still records their
files:

| Folder | Made by |
| --- | --- |
| `lost+found` | Formatting a disk as ext2, ext3 or ext4 |
| `System Volume Information`, `$RECYCLE.BIN` | Windows |
| `.fseventsd`, `.Spotlight-V100`, `.DocumentRevisions-V100`, `.TemporaryItems`, `.Trashes` | macOS |
| `.Trash-` and a user number, such as `.Trash-1000` | Deleting a file on a Linux desktop |

Varve cannot tell that the disk is missing, and the refresh removes files, when:

- the folder it is mounted on holds a file of its own; or
- the look meets 1,000 entries without a file, such as over 1,000 folders at the top.

The first is also true of a listing of the whole disk. A
[marker](../guide/add-a-disk-of-another-machine.md) closes both: Varve then
reads no disk without it.

### What a listing costs

Listing a disk sends no requests to a cloud provider. Listing a Bucket
sends billable LIST requests. The price depends on the provider and
region.

If you schedule `varve inventory create archive`, budget for a full
listing on each run.

S3 returns up to 1,000 keys per LIST response. Swath lists several
key ranges at once, so the request count can exceed one per thousand
objects. For example, S3 would need at least 478 responses for the 477,714
objects in the first row.

| Bucket and run date | Objects | LIST requests | Estimated cost at $0.005 per 1,000 requests |
| --- | ---: | ---: | ---: |
| `1000genomes`, 2026-12-03 | 477,714 | 1,039 on the first run, 1,043 on the second | ~$0.005 per run |
| `noaa-gestofs-pds`, 2026-11-15 | 37,064,981 | 39,016 | ~$0.20 |
| `sentinel-cogs`, 2026-11-17 | 1,091,787,122 | 1,129,194 | ~$5.65 |

The first two runs used `varve inventory create 1000genomes`, which
lists through Swath. The `swath list` command measured the two larger buckets.
For the NOAA request count, see the [Swath run report](https://swath.varve.io/runs/noaa-gestofs-pds/).

The estimates use the S3 Standard request rate in US East (N. Virginia)
at the time of the runs. For your region's rate, see
[Amazon S3 pricing](https://aws.amazon.com/s3/pricing/).

## Example

With the default retention of two, a second whole-disk listing leaves
the first available. The example uses `jq` and an empty folder on a small disk.

Both runs save every name and size on the disk, including outside `lab`.
Allow several minutes. Each listing that goes into use changes the shared
figures and removes older managed listings beyond retention without asking.

<!-- example: seed=empty -->
```sh
mkdir lab
varve storage add lab --slug work
varve inventory create work
varve inventory create work
```

<!-- example: continue -->
```console
$ varve inventory list work --status completed -o json | jq -c '.items[] | {id, in_use}'
{"id":"inv_dc8rijb7hv7e7hege1pg","in_use":true}
{"id":"inv_dc8rijcbuj6r5s8d45tg","in_use":false}
```

Both IDs identify completed listings. Only the newer listing has
`in_use` set to `true`.

## What it does not do

An inventory holds names, sizes and dates. It contains no file contents,
so it cannot serve as a backup. It does not update itself when files change.

Listing leaves the source files and objects untouched.

## Related

- [List a whole storage](../guide/list-a-storage.md)
- [Import a listing](../guide/import-a-listing.md)
- [Listings sent to a server](sent-listings.md)
- [Switch the inventory in use](../guide/switch-inventories.md)
