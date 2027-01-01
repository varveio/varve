# Stability

Varve is at 0.x. We try not to break existing commands, flags, fields
and output, but anything may change in a minor release, and the release
notes name what changed. A patch release fixes bugs and keeps them as
they are.

The CLI [`version`](../../cli/version.yaml) numbers the contract, as the
`v1` of `/api/v1` does, and not the release. The words *minor version*
and *patch release* are those of the HTTP contract
([*Stability*](../api/README.md#stability)): 0.1 is a minor version, and
0.1.1 a patch release of it.

The rule covers what a script or a program depends on:

- a command's name, its operands and their order;
- a flag's long name, its short letter, the form of its value and what
  it means;
- the exit codes, by the rows of `exit_codes`;
- `-o json`: it is the wire shape, under the rules of the HTTP
  contract (*Stability*). A member, and a value of an enumeration,
  may be added, and a program ignores what it does not know;
- `-o tsv`: the names in the header row, what a column holds, and the
  order of the columns there are. A later release may add a column,
  always after the last one, so a program reads a column by its name
  or its position and never by how many there are;
- with `-o json`, the error object on standard error, and its `code`;
- the forms of a TARGET, and which of them a word has;
- the name of each variable under `environment`, and what it is read
  as;
- the `varve/` that begins the `User-Agent` of a request to an endpoint
  ([*Identify the command line to an endpoint*](files-and-the-environment.md#identify-the-command-line-to-an-endpoint)),
  and not what follows it.

A later release, a patch release included, may add a command, a
flag, a format, a column and a variable. It takes no word from
`reserved`, and no letter, for another meaning than the one stated
there.

A reserved slug is added only by a new minor version, and its
release notes name the word: until then the word was a slug that
`--slug` took. From then on the
word is refused where a slug is given. No
machine or storage loses a slug it has ([`Slug`](../api/schemas/Slug.md)),
and a TARGET whose `HEAD` is that slug names what it named before,
with one exception. The scheme of a protocol that the version adds,
such as `vercel`, is also refused as a `HEAD`
([head lookup](targets-forms.md#look-up-the-head)). The ID of a
machine or storage with that slug still names it, and it can be given
another slug.

**Text for people is not covered.** What `table` and `wide` print, the
lines of one thing, the line of a write, the sentence and the steps of
an error, notes, warnings, progress and the help pages are stated in this
contract for this release, and the scenarios hold the binary to them
to the letter. Any later release may reword and rearrange them, a
patch release included, and no release notes have to list it. A program
reads `-o json` or `-o tsv`, and the exit code. The commands under
`hidden` are not covered either.
