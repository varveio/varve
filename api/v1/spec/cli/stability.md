# Stability

The first release is 0.1. The CLI [`version`](../../cli/version.yaml) numbers
the contract, as the `v1` of `/api/v1` does, and not the release. The
words *minor version* and *patch release* are those of the HTTP contract
([*Stability*](../api/README.md#stability)): 0.1 is a minor version, and 0.1.1 a
patch release of it.

**Stable** is a promise that holds within a minor version: a command
line that works in one release of it works in every later release of
it, and does the same. From one minor version to the next (0.1 to 0.2)
a stable part may change, which is what 0.x says of a release, and
only by name: the release notes of the new minor version list every
such change under a heading of their own, and a stable part they do
not list is as it was. The promise covers what a script or a program
depends on, but for what is marked experimental:

- a command's name, its operands and their order;
- a flag's long name, its short letter, the form of its value and what
  it means;
- the exit codes, by the rows of `exit_codes`;
- `-o json`: it is the wire shape, and the HTTP contract says what is
  stable in it (*Stability*). A member, and a value of an enumeration,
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
release notes list the word as they list every change to a stable part:
until then the word was a slug that `--slug` took. From then on the
word is refused where a slug is given, and nothing else changes. No
machine or storage loses a slug it has ([`Slug`](../api/schemas/Slug.md)),
and a TARGET whose `HEAD` is that slug names what it named before:
the reservation changes neither the form a word has nor what a
`HEAD` is looked up as ([head lookup](targets-forms.md#look-up-the-head)).

**Text for people is not covered.** What `table` and `wide` print, the
lines of one thing, the line of a write, the sentence and the steps of
an error, notes, warnings, progress and the help pages are stated in this
contract for this release, and the scenarios hold the binary to them
to the letter. Any later release may reword and rearrange them, a
patch release included, and no release notes have to list it. A program
reads `-o json` or `-o tsv`, and the exit code. The commands under
`hidden` are not covered either.

**Experimental.** A flag or a variable with `experimental: true` may
change or leave in any release, a patch release included, and no
release notes have to list it. A flag has the mark when it reaches a
part of the HTTP contract that is marked `x-experimental`; the path map
has it because the form of its value may change. Help prints
` (experimental)` after such a flag ([*Help*](help.md)). A flag that is stable
as
it is mostly used, and reaches such a part only with some of its words
or in one of its forms, has no mark, as help has one mark for a whole
flag: the table names those words and forms, and they are experimental
as a marked flag is. Marked in this release:

| What | Marked |
|---|---|
| registering a file of paths (`applyPathBatch`) | `register --file`, `--dry-run`, `--atomic` |
| grouped totals (`group_by`) | `find --group-by`, `--group-sort`, `--group-limit` |
| the usage report (`getUsage`) | `du`, the whole command: `--depth`, `--sort`, `--by`, `--tag`, `--query`, and what `-o json` and `-o tsv` print |
| reading a named inventory (`RefreshRequest.inventory_id`), including an imported folder or prefix listing (`Inventory.scope_prefix`) | `refresh --inventory` |
| file patterns for a path (`getFilePatterns`) | `summary`, the whole command, and what `-o json` and `-o tsv` print |
| the status view of the record (`view=status` of `getRecord`) | `status --include`, `--under`, `--tag`, and the whole `status` member of `status -o json` even without those flags |
| counting a value's paths by its effective basis (`basis: effective` of `listTagValues`) | `tag --list KEY`, which has no mark: its PATHS counts by that basis. `tag --list` without KEY is stable |
| the order of registered paths (`sort` and `direction` of `listPaths`) | `paths --sort`, `--reverse` |
| the newer orders (`EntrySort`: `registered`, `issue`, `tags`; `PathListSort`: `kind`, `tags`) | the words `registered`, `issue` and `tags` of `ls --sort`, which has no mark: its words `name`, `kind`, `size`, `on_disk`, `file_size`, `files` and `modified` are stable; and the words `kind` and `tags` of `paths --sort`, which is marked whole (the row above) |
| the path map | `VARVE_PATH_MAP` |

Plain `status` has a stable invocation and exit codes. Its table text may change in a patch release.
In `status -o json`, `home_path`, `own_machine`, `default_machine_slug` and `server.features` are stable.
The [server build members](../../openapi/components/schemas/Server.yaml) `server.name`, `server.version`, `server.commit`, `server.built_at` and `server.api_version` are experimental.
