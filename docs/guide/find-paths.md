# Find registered paths

Find the paths you recorded by where they are, what you measured or what
you wrote about them.

## Before you begin

Start with a folder where you have already registered paths. Substitute your
folder for `./lab/runs` and choose filters that match your record.

To try the example, choose an empty folder on a disk you can add as
`work` and start a [practice record](../concepts/record.md#example).
Have `jq` ready for the last step. The setup describes two runs and records
a project and seed for run 42.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve register ./lab/runs/42 --description 'Baseline run' --tag project=atlas --attr-json seed=7
varve register ./lab/runs/43 --description 'Follow-up run'
```

## 1. Narrow the results with filters

Varve searches registered paths at and below the folder you name.
Add `--all` to print every match. Size filters use saved figures,
which can miss data if a reading was incomplete.

<!-- example: continue -->
```console
$ varve find ./lab/runs --tag project=atlas --min-file-size 1KiB --registered-since 1d --all
PATH                KIND       FILES  ON DISK  REFRESHED
work:…/lab/runs/42  directory      1  …        0s ago
```

Run 42 matches all three filters. Leave out the folder to search the whole
record. For why `--tag` can match a value set on a parent, see
[Tags](../concepts/tags.md).

| To match by | Use |
| --- | --- |
| A tag that applies | `--tag project=atlas` |
| A tag set on the path itself | `--own-tag project=atlas` |
| A missing tag key | `--missing-tag owner` |
| The size shown in the row | `--min-size 1KiB` or `--max-size 1KiB` |
| The size of the files | `--min-file-size 1KiB` or `--max-file-size 1KiB` |
| Registration, measurement or modification time | `--registered-since 1d`, `--refreshed-before 30d` or `--modified-since 1d` |

- [Size and space on disk](../concepts/sizes.md)
- [Find filters, times and sort options](../reference/cli/find.md)

## 2. Search by words you remember

Run `varve search` with words from the description or path. Varve checks
the record for every term, and `--in` keeps the search inside the folder.

<!-- example: continue -->
```console
$ varve search 'Follow-up' --in ./lab/runs --all
PATH                KIND       FILES  ON DISK  REFRESHED
work:…/lab/runs/43  directory      0  …        0s ago
```

Search also matches directly set tag values, attribute keys and text
attribute values. [Search fields and filters](../reference/cli/search.md)

## 3. List what you registered under a folder

Run `varve paths` to check registrations in one place. With `--nearest`,
Varve includes only the first registered path on each branch below the folder.

<!-- example: continue -->
```console
$ varve paths ./lab/runs --nearest --all --fields path,description
PATH                DESCRIPTION
work:…/lab/runs/42  Baseline run
work:…/lab/runs/43  Follow-up run
```

Drop `--nearest` to include deeper registrations and the folder itself
if you registered it.

## 4. Match a numeric attribute

Pipe the JSON from `find --all` to `jq`. The filter checks every returned
registration for the number `7` in `seed` and prints its address.

<!-- example: continue -->
```console
$ varve find ./lab/runs --all -o json | \
  jq -r '.items[] | select(.attributes.seed == 7) | .storage_id + ":" + .path'
fs_dc8qobogarplf7vcvnv0:…/lab/runs/42
```

## Check it worked

Use the descriptions from `paths` to identify which run each search found.
You can pass the address from the `jq` filter directly to `varve show`
to verify the seed in `Attributes`.

If a path you expected is missing, list the folder with `paths --all`
without `--nearest`. If the path is there, try the filters one at a time
to see which one leaves it out.

## Next

- [Total sizes by owner](total-by-owner.md)
- [Browse a folder](browse-a-folder.md)
