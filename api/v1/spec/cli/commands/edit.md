# varve edit: rules

- When a tag was set (`--tag`, and `tag` with TARGET) on a folder of a
  Filesystem, and other Filesystems of the same machine are mounted at or under
  that folder, the tags do not reach them, a Filesystem being a storage of its
  own with its own registered paths. With `table`, the command then reads
  `listStorage` after its operation ([*One command, one
  operation*](../one-command-one-operation.md)) and prints one note on standard
  error, after its lines:
  `note: the tags of slug:path do not reach the Filesystems under it: `, and the
  address of the root of each such Filesystem, in the order of their paths,
  joined by `, `
  (`note: the tags of mac:data do not reach the Filesystems under it: scratch:, mac:/data/archive`). A Filesystem is under the folder when its `settings.machine_id` is that of the folder's Filesystem and its `settings.path` is the folder's path on the machine or below it by whole components. A failure of that read prints no note and changes neither the lines nor the exit code. Nothing is printed for a Bucket, when no tag was set, or with `-o json` and `-o tsv`

- When the command sends a Bucket's credentials to an endpoint whose scheme is `http`, it prints the note `storage add` prints for that Bucket, in the same words and with the same step (`storage add`), on standard error: once for the endpoint in a run of varve, and whether or not the command failed. It sends them for a live read that learns [which path was meant](../one-command-one-operation.md#reads-that-learn-which-path-was-meant), and for the first reading of a path it registers, when that reading was a live read made or tried: the answer's `refresh.source` is `live`, or `refresh.outcome` is `failed`. It is never printed when the Bucket is asked nothing: not when no reading was taken (`refresh.outcome` is `skipped`, as with --no-refresh, for a path registered already, and for a Bucket whose live listing is off), and not when the reading was of the inventory in use (`refresh.source` is `inventory`). Nor is it printed with `-o json`

## The TSV row

With `-o tsv`, use the `registered` columns of `paths --nearest` for the returned `registration`.
When `registration` is null, follow [the single-item rule for standard output with or without `--no-header`, and for notes and warnings from `table`](../output-columns.md#one-item-in-tsv).

## The Updated line

When `changed` is true and `created` is false, print `Updated slug:path`.

## The path details

Use the returned `registration` for [the `show` details that follow a registration receipt, excluding `Cost:`](register.md#the-registration-details).
Omit these lines when `registration` is null.

## The removal note

When `registration` is null, leave standard output empty and print the note `slug:path is not registered; nothing to remove`.
