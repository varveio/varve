# Register many paths from a file

Preview a list of paths and their metadata, then register them together.

## Before you begin

Choose a prefix in a Bucket you have already added. Use it in place of
`archive:runs/` in the commands below.

For the example, open a [practice record](../concepts/record.md#example) in an empty folder
and add `archive`.

<!-- example: seed=empty -->
```sh
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
```

## 1. Write the batch file

Put one item per path in `items`. Give each path relative to `runs/`
and include any description, tags or attributes you want to set.

The shell overwrites any existing `registrations.json`.

<!-- example: continue -->
```console
$ printf '%s\n' '{"items":[' \
  '  {"path":"42/","description":"Baseline run","attributes":{"seed":7}},' \
  '  {"path":"43/","tags":{"retention":"scratch"}}' \
  ']}' > registrations.json
```

## 2. Preview the changes

The dry run checks the file and shows what would change.

<!-- example: continue -->
```console
$ varve register archive:runs/ -f registrations.json --atomic --dry-run
created archive:runs/42/
created archive:runs/43/
```

Check that both paths are under `archive:runs/`. Here `created` means Varve
would register the path.

## 3. Apply the batch

With `--atomic`, Varve writes every item or none. A supplied description,
tag or attribute replaces the recorded value for that field or key.
This batch takes no live measurements.

<!-- example: continue -->
```console
$ varve register archive:runs/ -f registrations.json --atomic > /dev/null
```

[Batch file format](../reference/cli/register.md)

## Check it worked

Check the saved metadata on both runs.

<!-- example: continue -->
```console
$ varve show archive:runs/42/
…
Description:    Baseline run
…
Attributes:     seed=7
…
$ varve show archive:runs/43/
…
Tags:           retention=scratch
…
```

## Next

- [Registered paths](../concepts/registered-paths.md)
- [Targets](../concepts/targets.md)
- [Refresh a path](refresh-a-path.md)
