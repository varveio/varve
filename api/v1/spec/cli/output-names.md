# Names and shell arguments

A path, a key, a description or a storage's message may hold anything.
The CLI makes hidden characters visible in text and supplies a separate shell word for the paths that need one.

## Hostile names.

The following display rules apply in `table` and `wide`, and in the errors, warnings and notes printed with them and with `tsv`.

Replace each control character (U+0000 to U+001F, U+007F to U+009F), each format character, U+2028 and U+2029.
Print the code point as `\u{HEX}` in capital hexadecimal digits without leading zeros (`\u{1B}`).
No value can move the cursor, change a color, reorder what is read or hide part of itself.

A format character is any member of Unicode's general category `Cf`.
It includes the bidirectional controls (U+061C, U+200E, U+200F, U+202A to U+202E, U+2066 to U+2069) and the zero-width characters (U+200B to U+200D, U+2060, U+FEFF).
It also includes the soft hyphen U+00AD, the tag characters (U+E0001, U+E0020 to U+E007F) and the rest of that category.

A backslash is printed as it is.

Slashes divide a path into components.
A part printed alone, as `NAME` of `ls` is, keeps the components it has in the path.
A template has the components of the paths it describes.

In the same output, a space (U+0020) is replaced in one place only, where it cannot be seen: as the first or last character of a path component.
A table fills a cell with spaces, and the end of a line shows none.

| Position of the space in this output | What the CLI prints |
|---|---|
| First or last character of a path component | Print `\u{20}`. |
| Inside a component | Keep the space, as in `my runs` and the first space of `x  `, which prints as `x \u{20}`. |
| In a description or a message | Keep the space. |
| In the command of a step | Keep the space in the quoted word that shows it (see [Errors](errors.md#command-steps)). |

Every other space is printed as it is.
The Bucket key `runs/x ` prints as `archive:runs/x\u{20}`, distinguishable from the key `runs/x`.

A path printed with either kind of replacement is no longer a TARGET.
Text output prints [the form to type](#the-form-to-type) beside it as described below.

`-o json` gives the path exactly.
`-o tsv` uses the [TSV forms](output-columns.md#encode-a-tsv-value), which a program undoes and which leave a space as it is.

## The form to type.

The display `line\u{A}break` can mean a key with a line feed in it or the key that is those fourteen characters.

Text output adds a form to type for a path in which a character was replaced, including a space at an end of a component.
It also adds the form for a path that itself holds the characters `\u{`.
The form gives the TARGET as one POSIX shell word for the exact path.
No other path has it.

A path that holds U+0000 has no form, since no word of a command line can hold that character.
Add nothing for it, exclude it from the note below, and keep it in JSON.

### Quote the path as one word

A word in which nothing but such a space was replaced is written in single quotes.
Write each single quote in it as `'\''`, as the command of a step is
([Errors](errors.md#command-steps)).
Keep the space as it is, as in `'archive:runs/x '` for the key `runs/x ` of the
Bucket `archive`. A word in which another character was replaced is
written `$'…'`.
Within that word, use these spellings.

| Character in the word when another character was replaced | Shell spelling |
|---|---|
| Backslash | `\\` |
| Single quote | `\'` |
| Line feed | `\n` |
| Tab | `\t` |
| Carriage return | `\r` |
| Every other character that [Hostile names](#hostile-names) replaces, except a space | Use its UTF-8 bytes, each a `\` and three octal digits (`\033` for U+001B, `\342\200\213` for U+200B). |
| Every other character | Keep it as it is. |

The form therefore holds no character that a terminal acts on, and typed or pasted after a command in `bash`, `zsh`, `ksh` or a `sh` of POSIX.1-2024 it is the path.

### Show the form beside the displayed path

Keep the displayed path on one line.
The three rules below place the separate, labelled form or the note that points to it.
The Windows exception follows them.

For a path with a form, `show` prints the line `Type
as:` under `Path:`.

With `wide`, the following tables get a last column `TYPE AS` when at least one row has a path with a form.

- A table whose first column is a path as a TARGET (`paths`, `find`, `search`).
- The table of `ls`.
- The fixed table of `du`.

Print the form in those rows and leave the cell empty in every other row.
In `ls` use the form of the entry's `path`.
In `du` use the form of the row's whole path.
Left-align the column and never cut it to fit a terminal.

With `table`, print one note for the paths with forms.
For multiple paths it reads `note: N paths cannot be typed as
printed; -o wide has the form to type`.
For one it reads `note: 1 path cannot
be typed as printed; -o wide has the form to type`.

`TYPE AS` is a column of `wide` alone and never of `tsv`.
A TSV value reads back exactly by the [TSV rule](output-columns.md#encode-a-tsv-value).
JSON has the path itself.

On Windows, whose shells have no quoting that carries a control character, the line and the column are not printed and the note ends `; -o json has the exact path`.
