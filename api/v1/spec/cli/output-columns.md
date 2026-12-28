# TSV and column selection

TSV represents each item as a row of values. Three commands let callers choose which columns to print.

## TSV.

The CLI prints a header row of the columns' `tsv` names, then one row for each item.
It includes every column of `wide` in the entry's order, except [`TYPE AS`](output-names.md#the-form-to-type).

A row is a flat reading of the item.
The command's entry says where to read each column. A `tsv` name need not name a member of the JSON item.

The following columns illustrate how a command reads a value.

| TSV column in `ls` | File or object | Any other item |
|---|---|---|
| `size_bytes` | Read from the item's `entry`. | Read from its `subtree`. |
| `file_count` | Use 1, a derived count that no member of the JSON item holds. | Read the `subtree`'s count. |

## Encode a TSV value

The CLI prints values as JSON has them, including a number, a wire timestamp or `true`.
It prints a string without its quotes.
It prints an object such as `tags` as JSON on one line, with its keys in order and no space.
For null it prints `\N`.

| Character inside a TSV value | Encoding |
|---|---|
| Tab | `\t` |
| Newline | `\n` |
| Carriage return | `\r` |
| Backslash | `\\` |
| Every other control character (U+0000 to U+001F, U+007F to U+009F) | `\u{HEX}`, as [Hostile names](output-names.md#hostile-names) writes it. |

A row occupies one line. A value never holds a byte that a terminal acts on.
Because a backslash in the value is always `\\`, undoing the five forms recovers each value exactly.
No other character changes. A [format character](output-names.md#hostile-names) stays as it is.

`--no-header` omits the header here and in a table.

## One item in TSV.

A command that prints one item of a list takes `tsv` where its entry's `formats` include it.
Its `columns` name the list (`row`).
Use the item the operation answered. When the answer holds more, the command's entry identifies the item.

When the operation answers an item, the CLI prints the header row and one row for that item.
It prints the list's `-o tsv` row with the same columns in the same order and with the [same encoding](#encode-a-tsv-value).
For example, `varve storage show work -o tsv` prints the header and the row of `work` in `varve storage list -o tsv`.

| One-item TSV command and answer | Standard output |
|---|---|
| One-path command with `-o tsv`, answer has `registration: null` | Nothing, with or without `--no-header`. |
| Operation answers an item, with `--no-header` | The row alone. |

In one-item TSV output the CLI omits the notes and warnings the command prints with `table`.

## Choosing columns.

By default, `ls`, `paths` and `storage list` print the columns of their format.
Only these commands take the two column-selection flags described below. The `--fields` switch of `patterns` has its own meaning.

1. Start with the format's columns unless the caller gives `--fields NAMES`. In that case start with the named columns and no others, in the order given.
2. Append the columns named by `--add-field NAMES` after the format's columns or those of `--fields`. The caller may repeat the flag. Skip a column already printed.

A name is the `tsv` name of a row of the entry's `columns` in the [CLI contract](../../cli/commands/).

| Command and form | Column rows |
|---|---|
| `ls` | `contents` |
| `paths` without --nearest | `paths` |
| paths with --nearest | `registered` |
| `storage list` | `storage` |

Where the format [accepts selection](#refuse-invalid-column-selections), the caller may name any row, whatever the format.
Choose a `wide` column with `table`, or a column the entry calls `tsv only` with `table` or `wide`.

### Resolve a column name

A column can have two `tsv` names, such as `PATH` (`storage_id` and `path`).
With `table` or `wide`, either name prints the column.
With `tsv`, each name is a column of its own.

### Print the chosen columns

The header row of `tsv` has the `tsv` names.
A cell prints what the column prints without the flags.
In `tsv` a chosen null prints as `\N`, as in any other column.
The TSV header row prints unless `--no-header` says otherwise.

    varve ls work: --fields path,size_bytes -o tsv

This prints the header row `path`, a tab and `size_bytes`, with one row for each entry below it.
The flags choose what the CLI prints and nothing else.
It sends the same request. The notes, warnings and exit code do not change.

### Refuse invalid column selections

For the three commands, each of the following is a [command-line mistake](errors.md#command-line-mistakes).

- If NAMES is empty or holds an empty name, report `fields must not be
blank`.
- If the command has no column for a name, report `unknown field "NAME"; the fields are NAMES`, where NAMES is the command's names in the order of its columns, separated by `, `.
- If one `--fields` gives a name twice, report `duplicate field "NAME"`.

With `-o json`, either selection flag is also a command-line mistake because [JSON prints the whole answer](output-formats.md#json-is-the-wire-shape).
