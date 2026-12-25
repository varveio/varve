# Storage

Storage is a mounted Filesystem or a Bucket that Varve knows about.
Adding it gives Varve a place to register paths and gives you an address
to refer to in later commands.

## How it works

A Filesystem is one mounted filesystem, such as a disk mounted at
`/mnt/work` on `devbox`. A Bucket is an S3, S3-compatible or Google
Cloud Storage bucket, or an Azure Blob container.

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
a sandbox. Add the machine with `varve machine add`, then add the disk from
that machine with `varve storage add --machine`. Varve on that machine checks
the mount and writes its marker, and the server reads none of the disk. A
disk keeps the path its own machine uses, such as `D:\` on Windows.
See [Add a disk of another machine](../guide/add-a-disk-of-another-machine.md).

A Bucket belongs to no machine. Its address stays the same when Varve
runs on a different computer. The record can link it to a cloud account.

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

A machine and a cloud account have no paths of their own. In the record,
they identify the environment for a Filesystem or the provider account
for a Bucket.

## Related

- [Add a disk](../guide/add-a-disk.md)
- [Add a bucket](../guide/add-a-bucket.md)
- [Change a storage's settings](../guide/change-storage-settings.md)
