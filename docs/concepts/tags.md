# Tags

A tag is a `key=value` label you can use to find paths or total their
sizes. A tag can describe a whole branch of registered paths. You can
give a folder one owner and give a path within it an owner set directly.

## How it works

Varve looks for a tag on the path first, then in registered ancestors.
The nearest value wins for each key. If you remove a value set directly on
a path, it can inherit the value from above again.

Tags hold text. A key such as `project` gives that text a name you can
use across folders. Keys start with a lowercase letter or digit, and
Varve reserves keys beginning with `varve.` for its own labels.

[Tag keys and values](../reference/cli/tag.md)

An attribute such as the numeric `seed=7` belongs to the path where you
set it. For the values you can record, see the [edit reference](../reference/cli/edit.md).

### How a total divides files

Varve groups registered paths by the tag value that applies to each path.
With an inventory in use, a file contributes once, under the nearest
registered path that contains it. For paths nested inside other registered
paths, the parent gets only the files left after that division.

Without an inventory in use, Varve uses the last measurements of the
registered paths. Within one value, it uses an outer path's measurement
where it has one and skips the measurements below it. Two values can
overlap when an outer path and a path inside it have different owners.

For the counting rules, see the [grouping rules](../../api/v1/spec/cli/commands/find.md).

## Example

Dana owns `lab/runs` for project Atlas. Run 42 belongs to Lee, and the
seed is recorded on the parent alone. To try it, use a fresh
[practice record](record.md#example).

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve register ./lab/runs --tag owner=dana --tag project=atlas --attr-json seed=7 --no-refresh
varve register ./lab/runs/42 --tag owner=lee --no-refresh
```

The saved metadata for run 42 includes its own owner and the project
from its parent.

<!-- example: continue -->
```console
$ varve show ./lab/runs/42
Path:           work:…/lab/runs/42
Registered:     2026-12-03 18:48 UTC
Tags:           owner=lee
                project=atlas  (from work:…/lab/runs)
Path measured:  never
```

The parentheses name the path that supplies the project. With an inventory
in use, the file under run 42 counts toward Lee.

## What it does not do

A tag such as `retention=scratch` is a label in the record. It leaves
the files and any retention settings on storage as they were.

## Related

- [Tag a path](../guide/tag-a-path.md)
- [Find registered paths](../guide/find-paths.md)
- [Total sizes by owner](../guide/total-by-owner.md)
- [Inventories](inventories.md)
