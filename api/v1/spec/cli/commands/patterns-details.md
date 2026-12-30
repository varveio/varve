# Patterns steps and field details

The patterns report can print a command for a folder and show the fields of a pattern.

## Build the command for a folder

The command of `Next:` is `varve patterns`, the read flags below, those of `--values`, `--full` and `--outside` that were typed, and one target word.
Include the connection flags typed to `patterns` after `varve` as a [step](../errors.md#command-steps) has them, with no token value (`varve --endpoint URL patterns archive:raw/`).
Start the word with TARGET as it was typed, or the `HEAD:REST` that a local path was mapped to ([local path resolution](../targets-local.md#resolve-a-local-path)).
Then append the folder's name and a `/`.

| TARGET in the folder command | Separator before the folder's name | Example |
|---|---|---|
| URI of a Bucket with no `/` after the Bucket's name | Put a slash there. | `varve patterns s3://example-patterns/raw/` for `s3://example-patterns` |
| Filesystem folder where TARGET does not end in `/`, except the bare slug root below | Put a slash there. | `varve patterns work:runs/raw/` for `work:runs` |
| Root of a Filesystem typed as its slug, with nothing after the colon | Add no separator. | `varve patterns work:raw/` for `work:` |

Quote the word for a POSIX shell where it needs to be, so that the command can be pasted as it is printed.
Write a word with a control character as `varve patterns "$(printf '\NNN…')"`, each of its bytes as three octal digits.
A word that has a NUL can be no argument of any command. In the command's place the line then has `This folder contains NUL and cannot be passed as a command-line argument.`

The command of `varve du` is `varve du ` and TARGET as it was typed, or the `HEAD:REST` that a local path was mapped to.
Use the same connection and read flags, without the flags of the table, and print the word as a step prints a word it was given.

Both commands preserve a live read, including an implicit one. Before the target,
include `--live` or, for a public Bucket, `--anonymous` and any explicit
`--s3-region REGION`. Keep an explicit `--max-duration DURATION` on a live read.
Use `--` before a target starting with a hyphen. Never repeat a refresh.

The line `Next:` is never cut, so that what it prints can be pasted.
Where it is wider than the terminal it is left out, and `--full`, which cuts no line, prints it.

## Show fields under a pattern

With `--values` alone, print field lines under each pattern for each row of its group.
Give one line for each field of that row that prints in braces, in their order, and none for a field that has a `same_as_field`.
The flag adds these lines and changes no other. Folders have none.

In a suffix group, the field lines of each row follow one line of 16 spaces and `in the ENDING files:` (`                in the .bam files:`).
ENDING is the ending of that row, whose files the field lines count.

Start the field line with 16 spaces and the brace the field prints alone, at full width and with no letter.
Pad the brace with spaces to the widest brace of that row and two more.
Next print its kind, padded likewise.
Print `number` for `counter`.
Print `name` for `var` and `categorical`.
Otherwise print its `type` with a space for each `_`.

A field with no details has `no details` in place of all that follows its kind.
For a field with details, print `D values` after the kind, D being its `distinct`.
Print `1 value` for one, or `more than D values` where `distinct_more_than` is D.

When the field's `min` and `max` are not null, append `, MIN..MAX` and what its `range_status` says of the whole numbers between them that no file has.

| Status when both ends are present | Text after the count |
|---|---|
| `complete` | `, MIN..MAX, none missing` |
| `incomplete` with a `missing_count` of N | `, MIN..MAX, N missing` |
| `incomplete` with no `missing_count` | `, MIN..MAX, some missing` |
| `unchecked` | `, MIN..MAX, not checked for gaps` |
| Otherwise | `, MIN..MAX` |

For `date_compact` and a field with `calendar_timestamp`, stop the range at
`MIN..MAX`. Decimal gaps across calendar boundaries include impossible dates.

Last, print ` · N files each` when the field's `top_values` have one count N and D values of N files are every file of the row.
Use `1 file each` for one in that form.
When the counts do not meet that condition, print ` · commonest ` and its `top_values` in their order.
Print each as `VALUE (N files)`, joined by `, `.

For example, a field line reads `                {01..12}          number  12 values, 01..12, none missing · 2,016 files each`.
A line wider than the terminal leaves out its commonest values from the last, and is then fitted as any line is.

## Show every field under a pattern

With `--full --values`, each row shows every field, including a literal field or a field linked to another.
Under each row, or each ending of its suffix group, the line is `Field N · TYPE · D distinct · range MIN..MAX (STATUS) · top values VALUES`.
N is the placeholder. TYPE is its type in capitals.
D is its distinct count or `more than 256` when capped.
The range gives its observed ends and status.
An absent count or status prints `unknown` and absent ends or values print `unavailable`.
Each top value is printed as `VALUE (N files)`, in the order of the answer.
