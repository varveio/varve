# Help

`varve help COMMAND…`, `varve COMMAND… --help` and `varve COMMAND… -h`
print the same page on standard output and exit 0; so do `varve` and
`varve help` alone (the root page) and a group alone (`varve storage`). Help reads no
record, contacts no server and does not depend on the terminal or the
environment. `varve help TOPIC` prints a topic of `topics`. A page is made from the machine-readable CLI bundle (`api/v1/cli.yaml`)
and from nothing else, in this layout, with one empty line between two parts and a part with nothing in it left out:

1. the entry's `summary`, with a full stop;
2. its `description`, as written, or on Windows its
   `description_windows` when it has one;
3. `Usage:` and the entry's `usage`, indented by two spaces;
4. for a group, `Commands:` and one line for each command: two spaces,
   its name, spaces up to the longest name and two more, its summary;
5. `Examples:` and each example, indented by two spaces;
6. `Flags:` and one line for each flag of the entry, ordered by long
   name: two spaces; `-X, ` or four spaces; `--name`, a space and the
   value's word when it takes one; spaces up to the longest such text of
   the page and two more; the flag's `help`, then ` (required)` for a flag
   that must be given, ` (repeatable)` for one that may be repeated and
   ` (experimental)` for one marked `experimental`, in that order;
7. `Global flags:` and the global flags the command takes, in the same
   form and in one alignment with the flags above;
8. the page's last line: `See also: varve help targets` for a command
   that takes a TARGET, and for a group `Run "varve GROUP COMMAND --help"
   for a command.`

The root page is `root_help` with the rows of `start_here` in place of
its line `{{start_here}}` and the top-level commands listed in place
of its line `{{commands}}`, under the titles of `groups`, and a
topic is as written with the rows of `output_formats`, `exit_codes`
and `environment` in place of its marked lines; the comments above `groups` and
`topics` in the [CLI index](../../cli/index.yaml) say how. A `requires_capabilities` is
printed on
no page. The `interface` scenario compares every page with the page
made this way.
