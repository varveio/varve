# The record and the inventory

The record holds the paths people register, what they write about them,
and their latest observations. An inventory holds the entries from a
listing. A read can join those entries to the registrations that describe
them.

## The parts

| Part | What it is | Kept in |
|---|---|---|
| Storage | A Filesystem or a Bucket that was added | The record |
| Inventory | A dated listing of a storage or an imported scope. A storage may select one | Files at the inventory's location; the record holds its ID |
| Registered path | A path in one storage that someone chose to record | The record |
| Description, tags, attributes | What a person, a script or an agent wrote on a registered path | The record |
| Observation | The latest published measurement of a registered path, or nothing yet | The record |

A registered path has no ID of its own. Its storage and its path identify
it, so the same path string on two machines is two registered paths.

The [glossary](../glossary.md) has one line for each term, and
the [OpenAPI schemas](../../api/v1/openapi/components/schemas/) define them.

## Why the record is sparse

A storage can hold billions of files, and nobody can say something useful
about each one. People can say something about a folder: whose it is and
what it is for. So the record has no entry for each file. It has an entry
for each path someone registered, at any depth. The inventory can list files far beyond the registered paths.

A registered path is usually a folder, or a key prefix in a Bucket. It can
also be one file or one object: nothing stops you from registering,
describing and tagging a single file. Describing the folders higher up is
usually enough to start with, because what you write there reaches
everything below.

For an unregistered folder or prefix, `varve du` can show its size from an inventory
or read it live on a local disk or [supported Bucket](../guide/see-sizes.md#buckets-you-can-read-live).
For each tag key, the files take the closest setting on a containing registered path.

## One model for files and objects

A Filesystem has folders and files. A Bucket has keys, and a key prefix that
ends in `/` plays the part of a folder. Varve treats both as a path inside
one storage. The same commands register, describe, tag and measure a folder
on a disk and a key prefix in a Bucket, and a tag set on either applies to
everything below it.

The two differ in what a listing can tell. A Filesystem reports the space a
file takes on disk and may give one file several names. A Bucket reports a
storage class, from which a month of storage can be estimated.
[How Varve counts hard links](hard-links.md) and
[Pricing a Bucket measurement](cost-estimates.md) cover
each.

## Written and measured

Each registered path holds two kinds of statement, and they never mix.

- **Written.** A description, tags and attributes. They stay until someone
  changes them. A refresh never changes them.
- **Measured.** The observation: how many files, how many bytes, when it was
  read and from which source. Publication replaces it when the read meets the [settlement rules](refresh-publication.md).
  An edit never changes it.

So a path can be registered before anything exists there, and what was
written stays when the files are gone.

## How tags reach the files

A tag set on a path applies to every registered path below it that does not
set the same key. An attribute is a fact about one path and is not
inherited.

When an inventory is in use, a table grouped by one tag key counts each
file once: under the value of the nearest registered path above it that
sets the key, or in the row with no value when none does. A registered
path in between that sets only other keys does not change this. So one key
gives one view of the files, and two keys give two views of the same
files. [Ownership of grouped figures](grouped-figures.md) gives the
rules and the exceptions.

## What Varve does not keep

It keeps no file contents. An inventory holds what a listing reports for
each file, such as its name, size and modification time. Varve does not
move, copy or delete what is in storage.

## Where to read next

- [Managed inventory attempts](inventories.md) and [inventory selection](inventory-selection.md)
- [Resolving a target](targets.md)
- [How a refresh is published](refresh-publication.md)
