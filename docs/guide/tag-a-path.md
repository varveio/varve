# Tag a path

Set, change and remove a path's tags and attributes.

## Before you begin

For your own run, start at step 1 with a folder on a disk you have
already added. Use your folder wherever the example says `./lab/runs/42`.

For the example, start in an empty folder. Skip `storage add` if you
already added the disk.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
```

Stay in the folder that contains `lab`. The paths below start there.

## 1. Give the run an owner

Tagging a new folder registers it. See [Registered paths](../concepts/registered-paths.md).

<!-- example: continue -->
```console
$ varve tag ./lab/runs/42 owner=dana retention=scratch
Registered work:…/lab/runs/42 (1 file, … on disk)
…
Tags:           owner=dana
                retention=scratch
…
```

Dana looks after the run. The `retention=scratch` tag marks it as
temporary in your record.

## 2. Hand the run to Lee

Setting the same key again replaces Dana as the owner.

<!-- example: continue -->
```console
$ varve tag ./lab/runs/42 owner=lee
Updated work:…/lab/runs/42
…
```

## 3. Record the seed

An attribute holds a number, text or a boolean on one path. Children never
inherit it. See [Tags](../concepts/tags.md).

Save the random seed that produced `out.dat` as a number.

<!-- example: continue -->
```console
$ varve edit ./lab/runs/42 --attr-json seed=7
Updated work:…/lab/runs/42
…
Attributes:     seed=7
…
```

For every flag, see the [edit reference](../reference/cli/edit.md).

## 4. Remove a tag and an attribute

When the scratch label and seed no longer apply, remove those two keys
from the run. Lee keeps the owner tag.

<!-- example: continue -->
```console
$ varve untag ./lab/runs/42 retention
Updated work:…/lab/runs/42
…
$ varve edit ./lab/runs/42 --remove-attr seed
Updated work:…/lab/runs/42
…
```

## Check it worked

Read back the run and check that its only tag is now `owner=lee`.

<!-- example: continue -->
```console
$ varve show ./lab/runs/42
Path:           work:…/lab/runs/42
…
Tags:           owner=lee
Path measured:  … UTC, live
…
```

To see which keys you can reuse on another run, list the keys in your
record. Name one of them to see its values.

<!-- example: continue -->
```console
$ varve tag --list
KEY    PATHS  VALUES
owner      1       1
$ varve tag --list owner
VALUE  PATHS
lee        1
```

In this example Lee owns one registered path. For what each list counts,
see the [tag reference](../reference/cli/tag.md).

## How the browser shows keys

The browser groups a path's tags and attributes by the part of each key
before its first dot. Past eight, each prefix gets one heading, such as
`run.`, and its keys show without it. A key keeps its unit suffix,
and its hover names it whole.

The storage's header attributes lead the line under a path's title and
set the order of prefixes and keys. Set them as the root's attribute
`ui.header-attributes`. Attributes named `description.*`, such as
`description.source`, also show as a line under the path's description.

Use a tag for what is true of everything below a path, such as its owner.
Use an attribute for what describes the path itself, such as a run's
duration. Children never inherit an attribute, and Varve cannot group
paths by one. See the [glossary](../glossary.md) for header attributes.

## Next

[Find registered paths](find-paths.md)
