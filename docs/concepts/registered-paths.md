# Registered paths

A registered path is an address you chose to keep in the record. It can
name a folder, file, object or key prefix. You can give it a description,
then find that address again using what you wrote.

## How it works

Varve keeps one entry for an address in a storage. The entry holds the
description, any tags or attributes you set, and the last observation if
Varve has measured the path. A description gives you words to search for,
such as the purpose of a run.

You can register a path before you put data there. Writing metadata such
as a tag also registers the path. If you register the address again with
the same metadata, Varve keeps the existing entry.

### The first observation

Varve saves the registration before it measures the path. It can use a
saved listing that includes the path or take a live reading with a
five-second deadline where live reading is allowed. That reading can
leave part of the path unmeasured.

The registration stays if the reading fails. With `--no-refresh`, Varve
skips the first measurement altogether. See the
[register reference](../reference/cli/register.md).

In a Bucket whose figures `varve inventory count` stored, Varve first
reads the inventory under the new path and saves the path's figures with
the registration, so grouped totals stay counted. Removing a registration
gives its files back to the path above.

## Example

The record has a Bucket named `archive`. Adding it contacts no provider.

<!-- example: seed=empty -->
```sh
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
```

Here the registration gives the prefix a description without measuring it
or making a request to the Bucket.

<!-- example: continue -->
```console
$ varve register archive:atlas/2026/ --description 'Results kept for the paper' --no-refresh
Registered archive:atlas/2026/
Path:           archive:atlas/2026/
Description:    Results kept for the paper
Registered:     2026-12-03 17:51 UTC
Path measured:  never
```

`Path measured: never` tells you the entry has no observation yet. The
description is already available to everyone who uses the record.

## What it does not do

Registering a folder leaves its children unregistered unless you record
them too. Varve leaves the source data in place and keeps no file contents
in the registration.

On a Filesystem Varve can read, it refuses to register a symbolic link,
even with `--no-refresh`. See the [target rules](../../api/v1/spec/cli/targets-local.md#resolve-a-local-path).

## Related

- [Register a path](../guide/register-a-path.md)
- [Tags](tags.md)
- [Refresh](refresh.md)
