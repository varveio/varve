# Words and letters kept for later

The [`reserved` entry](../../cli/reserved.yaml) lists the words and letters kept for later.
None of them is a command or a flag in this release.
None is on a help page, and no command does what they name.

Twelve of the command words have [a message of their own](#words-for-data).
Every other reserved word or letter is an unknown command or an unknown flag, as any other word is.
For example, `varve data` is the mistake `unknown
command "data"`.

## Command words

`mv`, `cp`, `rm` and `sync` are the Unix words for moving, copying, deleting and synchronising what a storage holds.
`move`, `copy`, `delete`, `cat`, `get`, `put`, `download` and `upload` are the other words a person types for moving, copying, deleting, reading, fetching and sending it.

No command that changes the record alone will ever have one of these names.
That is why taking a path out of the record is `unregister`.
Varve keeps the twelve words for commands that act on what a storage holds in those ways, and `data` for a group of such commands.
Whether the words would stand at the top or under `data` is not decided.
Keeping all of them free keeps both open.
`cloud` is kept for a future group of commands.

## Words for data

Varve keeps a record of where data is. It does not copy, move, upload or download data at this time.
It does not read file contents. It has no command that deletes data.

When the first word after `varve` and its global flags is one of the twelve, the CLI explains which limit applies and what to do instead.
This replaces `unknown command`.
It is still a [command-line mistake](errors.md#command-line-mistakes), with exit 2 and nothing on standard output.
In text, standard error has two lines in error form, the `sentence` and the one `step` for the word in [`reserved.data_words`](../../cli/reserved.yaml).

    error: varve has no command that deletes data: it keeps a record of where data is
      to take a path out of the record, which deletes nothing in storage: varve unregister TARGET

For a data word in command position, the CLI does not check what follows as a separate operand or flag mistake.
For example, `varve rm -rf old` prints those two lines instead of `unknown flag`.
`--help` or `-h` after the word prints the same two lines with the same exit code.
So does `varve help WORD`. The word has no [help page](help.md).
Only the top is meant. In a group (`varve storage rm`) such a word is an unknown command, as any other is.

A step names only commands of this release and tools outside Varve.
A release that adds a command for what a word names changes the word's row with it.

With `-o
json` before a top-level data word or after it, the error object has the code `NOT_A_DATA_TOOL`.
The sentence is its `message`.
Its `details` has the one member `word`, the word that was typed.
Its `request_id` is null.
The code is the command line's own. No operation answers it.
The [`ErrorCode` schema](../../openapi/components/schemas/ErrorCode.yaml) omits it, and a program treats it like any code it does not know.

`add` is answered in the same way, at the top and nowhere else.
It is no word for data and is not kept: it is the name of `storage
add`.
A person who types `varve add` means that command or `register`, and the row of `add` in `reserved.data_words` names both.
Its code with `-o json` is `NOT_A_DATA_TOOL` as well.

## Flags

`--force` waives one refusal, the one that the flag's help names. It has no short form.
It never makes a command replace or delete a file or an object in the storage the command is about, with one exception.
`storage remove --force` deletes the listing files that Varve itself wrote for the storage's managed inventories.
It deletes them under Varve's home, where they are kept, also when the home is on the disk being removed.
Nothing else in a storage is deleted, and an inventory that was imported never is.
The marker, the one thing Varve writes to a storage, is never replaced, and a removal leaves it where it is.

`-f` is `--file`, wherever a command reads a file. It is never `--force`.

With `--dry-run` the command writes nothing to the record or to a storage.
It reports what it would do. No command gives the name another meaning.

`-n` is kept as the short form of `--dry-run`, and `-r` for `--recursive`.
No command has either letter in this release, and none will take it for anything else.
