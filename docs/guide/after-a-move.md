# Update the record after a move

Carry the descriptions, tags and attributes of a moved path to its new address.

## Before you begin

Move the data with your usual tool and check the destination. Choose the
sequence for your move. To try either example, start with a fresh
[practice record](../concepts/record.md#example).

## Within one storage

### 1. Relink the old address to the new one

Suppose you renamed `archive:runs/42/` to `archive:runs/43/`.
For the example, record the original run and a child.

<!-- example: seed=empty -->
```sh
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
varve register archive:runs/42/ --no-refresh --tag project=atlas
varve register archive:runs/42/sub/ --no-refresh
```

If anything is registered at or below the destination, Varve refuses the move.
Otherwise Varve makes three changes together.

- It transfers the description, direct tags and attributes of each registration in the branch.
- It removes the old registrations.
- It discards their saved measurements.

If you move the branch under a different parent, it inherits tags from
its new ancestors. See [Tags](../concepts/tags.md).

<!-- example: continue -->
```console
$ varve relink archive:runs/42/ archive:runs/43/
Relinked archive:runs/42/ to archive:runs/43/
Relinked archive:runs/42/sub/ to archive:runs/43/sub/
```

### 2. Check the new addresses

Both registrations should appear under the new name.

<!-- example: continue -->
```console
$ varve find archive:runs/ --all
PATH                  KIND  FILES  SIZE  REFRESHED
archive:runs/43/      —         —     —  never
archive:runs/43/sub/  —         —     —  never
```

## Between two storages

### 1. Export the old registration

Suppose you moved `archive:runs/42/` to `cold:runs/42/`. For this example,
add both Buckets to the fresh practice record and register the run. You need `jq`.

<!-- example: seed=empty -->
```sh
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
varve storage add s3://example-cold --s3-region eu-west-1 --slug cold
varve register archive:runs/ --no-refresh --tag owner=dana
varve register archive:runs/42/ --no-refresh -d 'Baseline run' --tag project=atlas --attr-json seed=7
```

Use `varve find archive:runs/42/ --all` to identify registered children.
Transfer each child you moved the same way.

The export overwrites `registrations.json` with this path's description,
direct tags and attributes. It leaves out inherited tags, registered
children and saved measurements.

<!-- example: continue -->
```console
$ varve show archive:runs/42/ -o json | \
  jq -e '{items: [{path: "42/", description, tags, attributes}]}' > registrations.json
```

### 2. Register the destination and check the copy

Use an unregistered destination. Values in the file can overwrite metadata
on an existing registration. The new path inherits tags from its new parents.

<!-- example: continue -->
```console
$ varve register cold:runs/ -f registrations.json
created cold:runs/42/
$ varve show cold:runs/42/
Path:           cold:runs/42/
Description:    Baseline run
Registered:     2026-12-03 18:48 UTC
Tags:           project=atlas
Attributes:     seed=7
Path measured:  never
```

Compare the copy with the original. Here the project and seed carried
over. Set `owner=dana` at the destination if Dana still owns the run.

### 3. Unregister the old address

Varve refuses to unregister a path with direct metadata. `--force`
permanently deletes that registration and its metadata. Children still
registered at the old address lose any tags they inherited from it.

<!-- example: continue -->
```console
$ varve unregister archive:runs/42/ --force
Unregistered archive:runs/42/
  Description: Baseline run
  Tags: project=atlas
  Attributes: seed=7
```

### 4. Check the new address

Find the run by the project tag set on it directly. Only the new address should appear.

<!-- example: continue -->
```console
$ varve find --direct-tag project=atlas --all
PATH           KIND  FILES  SIZE  REFRESHED
cold:runs/42/  —         —     —  never
```

## Next

- [Register many paths from a file](register-many-paths.md)
- [Refresh a path](refresh-a-path.md)
