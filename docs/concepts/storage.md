# Storage

Storage is a mounted Filesystem or a Bucket that Varve knows about.
Adding it gives Varve a place to register paths and gives you an address
to refer to in later commands.

## How it works

A Filesystem is one mounted filesystem, such as a disk mounted at
`/mnt/work` on `devbox`. A Bucket is an S3, S3-compatible or Google
Cloud Storage bucket, an Azure Blob container or a Vercel Blob store.

A Filesystem holds folders and files. A Bucket holds objects with keys,
which can share a prefix. Varve keeps the kind and location with each
entry so it knows which place you mean. See [Targets](targets.md) for
how a path names a place inside storage.

### Slug, ID and root

The slug is the short name you type, such as `work` or `archive`.
Varve also gives each storage an ID when you add it. A Filesystem's ID
begins with `fs_` and a Bucket's with `bk_`. The ID stays the same
if you change the slug.

The root is the top of a mount or the whole bucket or container.
With a slug, `work:` names the disk's root and `archive:` names the
Bucket's root. A Filesystem without a slug is named by its machine
and mount, as in `devbox:/mnt/work`.

### Machines

A Filesystem belongs to a machine because its mount path only makes
sense there. In Varve, a machine means the environment that can reach
the disk at that path. It can be a container with its own mount paths.
Two machines can each have a disk mounted at `/mnt/work`.

A record can hold a disk of a machine its server does not run on, such as
a sandbox. Varve on that machine checks the disk and writes its marker, and
reads the disk for every command run there that needs it: a refresh, a
listing, a first size. It sends what it read, and the server reads none of
it. A disk keeps the path its own machine uses, such as `D:\` on Windows.
See [Add a disk of another machine](../guide/add-a-disk-of-another-machine.md).

A Bucket belongs to no machine. Its address stays the same when Varve
runs on a different computer. The record can link it to a cloud account.

### Readers

A Bucket's reader is who reads it: the `client` or the `server`. A
Bucket read by the client is read by the client that runs each command,
with the credentials found there, which sends the server what it read.
The server refuses to read it, and needs no cloud credentials for it. A
Bucket read by the server is read by the server alone, with its
credentials.
`storage add --reader` and `storage edit --reader` set it; without it, a
Bucket takes the server's default, `server` unless the server was
started with `--default-bucket-reader client`. Without a server, the
command reads every Bucket itself. A disk has no reader: its machine
reads it. Through a server, `ls`, `du` and `patterns` read a Bucket read by the client from its listing in use, `--live` is refused, and `--refresh` or `refresh` of a prefix uploads a refresh patch and updates the inventory in use when it is refreshable.

Varve never falls back from one reader to another: a read that cannot
be made by its reader fails, and says so.

## Example

On `devbox`, the folder `lab` sits on the disk named `work`.
The Bucket `archive` is the one at `s3://example-archive`. Try these
addresses in a [practice record](record.md#example).

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve machine edit --slug devbox
varve storage add lab --slug work
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
```

These reads show how Varve describes each entry from the record.

<!-- example: continue -->
```console
$ varve storage show work
Address:              work:
…
Kind:                 filesystem
URI:                  file://…
Machine:              devbox (this machine)
…
$ varve storage show archive
Address:              archive:
…
Kind:                 bucket
Protocol:             s3
URI:                  s3://example-archive
…
```

The disk's entry names its machine. The Bucket's entry names its provider
protocol and address.

## What it does not do

By default, adding a Bucket saves its settings and makes no provider
request. Your first listing checks access. Adding a disk checks the
mount and normally measures the folder you named.

A reader says who reads a Bucket, not who may change the record:
anyone with the server's token can send a read
([Security policy](../../SECURITY.md#readers-and-the-token)).

A machine and a cloud account have no paths of their own. In the record,
they identify the environment for a Filesystem or the provider account
for a Bucket.

## Related

- [Add a disk](../guide/add-a-disk.md)
- [Add a bucket](../guide/add-a-bucket.md)
- [Change a storage's settings](../guide/change-storage-settings.md)
