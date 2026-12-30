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
| A tag set on the path itself | `--direct-tag project=atlas` |
| A missing tag key | `--missing-tag owner` |
| The size shown in the row | `--min-size 1KiB` or `--max-size 1KiB` |
| The size of the files | `--min-file-size 1KiB` or `--max-file-size 1KiB` |
| Registration, measurement or modification time | `--registered-since 1d`, `--refreshed-before 30d` or `--modified-since 2026-12-01` |

A date is that day in UTC, and `30d` is 30 days ago.
Sizes take `10G`, `10gb` or `1.5TiB` ([all the forms](../../api/v1/spec/quantities.md)).

- [Size and space on disk](../concepts/sizes.md)
- [Find filters, times and sort options](../reference/cli/find.md)

## 2. Write a query

Each filter flag is shorthand for a condition. With `-q` you write the
conditions yourself, and Varve joins them with the flags you give.

<!-- example: continue -->
```console
$ varve find ./lab/runs -q 'project:atlas @seed:>5 -owner:*' --all
PATH                KIND       FILES  ON DISK  REFRESHED
work:…/lab/runs/42  directory      1  …        0s ago
```

Run 42 has the project tag, a seed above 5 and no owner. A condition
names a field and what to match:

| Condition | Matches |
| --- | --- |
| `project:atlas` | a tag that applies, the same as `--tag project=atlas` |
| `direct:project:atlas` | a tag set on the path itself, the same as `--direct-tag project=atlas` |
| `@seed:>5` | an attribute |
| `size:>1GiB`, `file_size:<=1MiB`, `files:>100` | a figure of the last refresh |
| `modified:<now-90d`, `registered:>=2026-01-01` | a time |
| `-owner:*` | the paths without an owner, the same as `--missing-tag owner` |
| `env:prod,dev` | any of the values |
| `stage:raw OR stage:tmp` | either condition; group them with parentheses |

A word without a colon is free text, found in the path, the
description, a tag value set on the path, or an attribute. The built-in
words, such as `size`, `modified` and `registered`, are the words of
`--sort` too: `--sort file_size` orders by the size of the files, and
`--sort project` by the project tag. A built-in word never holds a dot,
so a key such as `my-core.pipeline` is always a tag. Quote a key that
is a built-in word to mean the tag: `"size":large`.

These characters mean something in a query. Quote a value, or put `\`
before the character, to take it to the letter:

| Character | Means | To the letter |
| --- | --- | --- |
| space, tab, newline | ends a condition | `owner:"Ana Diaz"` or `owner:Ana\ Diaz` |
| `,` in a match | any of | `owner:"Diaz, Ana"` or `owner:Diaz\,\ Ana` |
| `*` in a match | any characters | `note:"5*"` or `note:5\*` |
| `..` in a match | a range | `note:"a..b"` |
| `>` `>=` `<` `<=` first in a match | a comparison | `note:">5"` |
| `(` `)` | a group | in quotes, or `\(` |
| `"` | starts and ends text taken to the letter | `\"` |
| `\` | takes the next character to the letter | `\\` |
| `-` first in a condition | leaves it out | quote the word: `"-tmp"` |
| `OR`, `AND` alone | join conditions | `"OR"` |

If you know Datadog's search: a comma here means "or", where Datadog
reads it as part of the value.

[The full syntax](../../api/v1/spec/api/schemas/PathFilter.md#query)

## 3. Search by words you remember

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

## 4. List what you registered under a folder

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

## 5. Match a numeric attribute

Pipe the JSON from `find --all` to `jq`. The filter checks every returned
registration for the number `7` in `seed` and prints its address.

<!-- example: continue -->
```console
$ varve find ./lab/runs --all -o json | \
  jq -r '.items[] | select(.attributes.seed == 7) | .storage_id + ":" + .path'
fs_dc8qobogarplf7vcvnv0:…/lab/runs/42
```

## 6. Search in the browser

A storage's page has the tabs **Inside**, **Patterns**,
**Registered paths** and **Overview**. On **Registered paths**, type a query in the search bar,
or press `/` to reach it. Each condition shows as a pill; click the bar
to edit the query as text, and press Escape to see the pills again.
Click a tag column's heading to sort by it.

The list hides the folders that `varve inventory analyze` registered
automatically, as `varve find` does: Varve registered them to keep their
totals. The line above the list counts them; **Show** lists them too,
each marked *automatic*.

Keys are listed in one order everywhere: featured keys first, then the
most used. The row under the search bar shows the values of the first
key in that order that has a choice here: two or more values, none of
them on nine in ten of the paths. Pick another key from its label.

To see which registered paths lie inside which, choose **Nested** at
the end of the row of controls. It lists the nearest registered paths
under the location, as `varve paths --nearest` does, and says how many
registered paths lie below each. Open a row with its triangle, or with
the Right and Left keys, to list its own nearest paths in place; the
address and the location stay the same. A path is shown from the row
above it, with the folders skipped between them dim. Nested needs no
query, no grouping and the path order. While one of them is set, the
list shows as usual, and a line under the control says so: a query's
matches show as a list until you clear it, and **Sort by path** puts
the path order back. Registered paths opens a folder in place; Inside
walks into it.

The **Overview** has its own search bar, over the files rather than the
registered paths, as `ext:bam file_size:>=1MiB modified:<now-90d`. A click on a
tag value or a file type writes its condition into that bar, in place of
the one on that field. A click on a size band or a bar of the timeline
narrows to it, keeping the bounds you typed. It reads a file's fields: tags, `ext`, `size`,
`file_size`, `on_disk` and `modified`. Terms for registered paths, as
`@task.exit-code:137` or `path:`, stay in the **Registered paths** bar,
and the Overview names them under its own. Terms on tags, negated or
joined by OR among them, are copied between the two bars when you switch
tabs; `direct:` terms are not. Each tab keeps its own query.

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
