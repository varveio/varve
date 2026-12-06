# Acceptance suite

The scenarios here say what a built `varve` must do. They run the binary as
a user would and read only what it prints, what it exits with and what it
leaves on disk. This directory is its own Go module and imports nothing from
`github.com/varveio/varve`, so a scenario cannot call an internal function
even by mistake.

Describe affected scenarios and the reason for each change in the pull
request. If a scenario fails, fix the product or report the failure.

## Run it

Build the binary, then name it in `VARVE_BIN`:

```bash
make build
cd acceptance
VARVE_BIN=$PWD/../bin/varve GOWORK=off go test -count=1 ./...
```

One scenario, or several:

```bash
VARVE_BIN=$PWD/../bin/varve GOWORK=off go test -count=1 -run 'TestScenarios/(version)$' ./...
```

`VARVE_BIN` must name a program the system can start; a relative path is
read from this directory, and on Windows the path ends in the file's
extension (`varve.exe`). The suite starts the binary once before any
scenario. If `VARVE_BIN` is unset or the binary cannot be started, or if a
scenario breaks a rule under *Add a scenario* or misuses one of *The
harness's own commands*, the test fails with one line and runs no scenario.
The suite never looks for `varve` on `PATH`. Add `-v` to see each command
and its output.

## What a scenario gets

Each scenario runs in its own work directory, `$WORK`. The binary is started
in the scenario's current directory with these variables:

| Variable | Value |
|---|---|
| `HOME` (and `USERPROFILE`) | `$WORK/.home`, an empty directory |
| `VARVE_HOME` | `$WORK/.varve-home`, which does not exist until a command creates it |
| `TMPDIR` (`TMP` on Windows) | `$WORK/.tmp` |
| `PWD` | the scenario's current directory |

A scenario can change the home, record or temporary directory with `env`,
and the binary sees the change. It gets no other variable unless the
scenario sets one of these itself, with `env`, `capture` or `freeport`:

| Variable | For |
|---|---|
| any name that starts `VARVE_`, such as `VARVE_PATH_MAP` and `VARVE_OUTPUT` | Varve's own settings |
| `NO_COLOR`, `TZ` | what shapes output |
| any name that starts `AWS_`, `GOOGLE_` or `AZURE_`, and `STORAGE_EMULATOR_HOST`, `GCE_METADATA_HOST` | the endpoint and credentials a Bucket scenario points at a local server |

```
env VARVE_OUTPUT=json TZ=UTC
```

Nothing set by the person running the suite reaches the binary, not even
`PATH`; Windows adds `SYSTEMROOT`, which its programs need. So no scenario
can read or write a real record or real credentials. A variable that is not
in the two tables reaches the programs run with `exec` and not the binary,
until its name is added in `scenarios_test.go`. A variable set to nothing is
not passed. `VARVE_BIN` is the suite's: a scenario cannot set it.

Because the three directories sit in `$WORK`, build any tree a scenario
measures in a subdirectory of its own.

On Windows, `$SERVE_SOCKET` names a unique pipe. Scenarios that exercise
the server over TCP can pass `--socket $SERVE_SOCKET` on Windows so the
servers can also open their local listeners in parallel. The `http`
scenario starts its server with the default listener.

The scenario's own commands also get `SCENARIO_HELPERS`, the absolute path
of `testdata/scenario-helpers`, which holds helper files that several
scenarios share; the binary does not get it. A scenario copies the helpers
it uses into `$WORK` in one block of lines, after its opening comment and
before any other command, and ends the block with a blank line:

```
cp $SCENARIO_HELPERS/lab-path.sh lab-path.sh
cp $SCENARIO_HELPERS/text-lab.jq text.jq
```

Each line is exactly `cp $SCENARIO_HELPERS/SOURCE NAME`, with no
`[condition]` or `!`, and `NAME` has no directory. A `NAME` is copied once
and is not also a file or folder of the scenario. No other line, and no file
of the scenario, names `SCENARIO_HELPERS`, so a scenario cannot write to the
shared files. Share a helper only when its bytes are the same in every
scenario that uses it.

## Add a scenario

A scenario is one [testscript](https://pkg.go.dev/github.com/rogpeppe/go-internal/testscript)
file, `scenarios/<name>.txtar`: commands first, then the files they use.

Write it for a person to read, as the `du-*` scenarios are:

- One behaviour a scenario, named for it: `du-sort`, `du-usage`. A failing
  name then says what broke.
- Open with a sentence or two on what it checks. Comment only what the
  commands cannot say, such as what the fixture holds.
- Repeat the few setup lines each scenario needs rather than hide them:
  every `varve` command stays in view. A fixture several scenarios share
  goes in `testdata/scenario-helpers/`.
- `exec jq`, `exec python3` and `exec sh` need no `[!exec:…] skip` line:
  the harness fails a scenario that runs a missing one, or skips it when
  that is explicitly allowed.

- `<name>` has only lowercase letters, digits and `-`. It is the scenario's
  public name. Use `TestScenarios/<name>` to select it with `go test -run`.
  Any other file in `scenarios/` fails the whole suite.
- Run the binary with the `varve` command, which expects exit status 0, and
  `! varve …` where it must exit with a status above 0. At least one `varve`
  line has no `[condition]` and no final `&`, so that no scenario passes
  without running the binary to its end; a line whose last word is only
  variables, as in `varve show $ID`, or only `&` and variables, is not that
  line, since the word could be `&` when the line runs.
- `exec varve` is refused: it would run whatever is on `PATH`. So is `exec`
  of a program whose name has a variable in it, as in `exec $TOOL`, which
  could be that `varve`. A variable may stand in the program's directory
  and in its arguments: `exec $WORK/bin/tool $ID`.
- Check that a command left nothing at a path with `absent path…`. `! exists`
  is refused: it takes a dangling symbolic link for nothing.
- `stop` is refused: it would pass the scenario before its assertions. To
  leave a scenario out on some system, use `[condition] skip`. The suite
  reports a skip.
- Write each command's name, and a `[condition]` or `!` before it, out,
  without quotes or variables.
- Put a space before the `#` of a comment, and quotes around a `#` that is
  not one. Put quotes around white space that is not a space or a tab.
- A file after the commands is named by a path inside `$WORK`: not an
  absolute path, not one that climbs out with `..`, and without variables.
- Name `$SCENARIO_HELPERS` only in the block of copies that *What a
  scenario gets* describes.
- The other commands (`stdout`, `stderr`, `exists`, `cmp`, `exec` for other
  programs, and the rest) are testscript's own.
- Expected results come from how the scenario built its input, or from a
  program that is not Varve (`du`, `find`). Do not ask `varve` whether
  `varve` is right.
- Show what the user sees. Compare a table, or a message of more than one
  line, whole: with `cmp`, or with `cmpvars` when it holds a value that
  changes from run to run, such as an age or a time. A short message can
  be one pattern from `\A` to `\z`. Check that a stream is empty with
  `empty`, and state a fact of JSON as `exec jq -e` of that fact. Keep a
  pattern for one line that matters among others, or for output whose
  spacing moves with such a value.
- Show that the scenario can fail before relying on it.

## The harness's own commands

Besides `varve` and `absent`, the harness adds the commands below. Each is
checked before any scenario runs: a line that misuses one fails the whole
suite, as a broken rule above does. The `varve` commands and flags in the
examples only show the form of a line; the specifications name the real
ones.

### `status`: the exact exit code

`status N` passes only when the `varve` of the line above it exited with
exactly `N`. It is the next command after the `varve` or `interrupt` line it
checks, with only comments and blank lines between them, and that line
still needs its `!` when `N` is not 0. The output of the checked line is
still there for `stdout` and `stderr` after `status`.

```
! varve no-such-command
status 2
stderr 'unknown command'
```

A `status` line has every `[condition]` of the line it checks, so that it
never runs where that line did not:

```
[!windows] ! varve no-such-command
[!windows] status 2
varve version
```

### `stdin`: standard input

testscript's `stdin file` gives the file to the next `varve` line as its
standard input, as it does for `exec`, and to that line only. `stdin stdout`
gives it the last command's output.

```
stdin paths.txt
varve register -f -
```

### `tee`: standard output while `varve` runs

`tee host:port` gives the next `varve` line a reader, and that line only:
what the `varve` prints on standard output is also sent to the TCP address,
as it is printed and before the `varve` ends. A program of the scenario's
that listens there knows what has been printed so far, and can hold back
what the `varve` waits for until it has read what should be printed by
then. `stdout` reads the same output after the line as it does without
`tee`. The line runs to its end, without `&`, and fails when nothing listens
at the address or the reader does not take what it is sent.

```
tee 127.0.0.1:$READER
varve find --all -o tsv
```

### `capture`: output into a variable

`capture NAME file [pattern]` sets the variable `NAME` from the text of a
file, where `stdout` and `stderr` name the output of the last command.
Without a pattern the text must be one line, and that line is the value.
With one, the value is the first match of the regular expression, or what
its first parenthesised group matched if it has a group. Capturing nothing
fails.

```
varve register /data/a -o json
capture ID stdout '"id": *"([^"]+)"'
varve show $ID
```

### `empty`: no output at all

`empty file` passes only when the file has no bytes, where `stdout` and
`stderr` name the output of the last command. A single line break is not
empty.

```
! varve no-such-command
status 2
empty stdout
```

### `cmpvars`: whole output with the values of one run

`cmpvars file want NAME…` compares a file, or `stdout` or `stderr`, with
the file `want` in which each `@NAME@` is replaced by the value of the
variable `NAME`. Only `want` is changed: the output is compared as it was
printed, byte for byte, and a difference is shown as a diff. Capture each
value first, with a pattern that holds it to its form. `want` is a file,
as `cmp`'s second is, and its placeholders are filled in one pass: a value
that looks like `@NAME@` is text. Each `NAME` is named once, must be set
and must appear in `want`, and `want` may hold no `@NAME@` that the line
does not fill.

```
varve du plain:
capture AGE stdout '^plain: .* ([0-9]+[smhd] ago)$'
cmpvars stdout want/table.txt AGE
```

One value used in several places, such as the age of every row, is so
held to be the same in each. Use `cmp` where nothing changes between
runs; testscript's `cmpenv` reads every `$` in the file, as in `$2,358`,
as a variable.

### `varve … &`, `waitfor`, `freeport`, `interrupt`: a `varve` in the background

A `varve` line that ends in `&` starts the binary and goes on to the next
line. One runs in the background at a time. It is killed when its scenario
ends, if it is still running then.

`waitfor file path` waits until something is at the path, and
`waitfor tcp host:port` until a TCP connection there is accepted. Either
gives up after 30 seconds, and at once if the `varve` in the background has
ended. `freeport NAME` sets `NAME` to a free TCP port on `127.0.0.1`, for a
scenario that chooses the port itself; an address the binary writes to a
file is read with `capture`.

`interrupt` ends the `varve` in the background as Ctrl-C would, and then
stands for the line that started it: it expects exit status 0, `! interrupt`
expects a status above 0, `status` checks the exact code, and `stdout` and
`stderr` read everything that `varve` printed. Wait until the `varve` is
ready before interrupting it; one that is still starting may die of the
signal, which fails the line. So does a `varve` that has already ended:
`interrupt` is for one that is still running.

```
freeport PORT
varve serve --listen 127.0.0.1:$PORT &
waitfor tcp 127.0.0.1:$PORT
varve version
exec curl -s http://127.0.0.1:$PORT/v1/health
interrupt
status 0
```

The `varve` in the background does not count as the line that runs the
binary to its end, so the scenario has another, here `varve version`.

### `hardlink`, `fill`, `sync`, `deny`, `allow`, `hold`: a tree that an archive cannot hold

These build a fixture the same way on Linux, macOS and Windows, so that a
scenario needs no shell to build its tree. testscript's own `symlink NEW ->
TARGET` makes a symbolic link; on Windows that needs Developer Mode, or a
user allowed to make links.

- `hardlink OLD NEW` gives the file OLD a second name.
- `fill zeros N PATH`, `fill random N PATH` and `fill hole N PATH` make a
  file N bytes long of zero bytes, of random bytes, which no disk can keep
  in less space, or of a hole that holds no data and that a disk that keeps
  sparse files gives no space. The file is written out before the line
  ends.
- `sync` has the system write out what it holds for the disks, as `sync`
  does. A disk may put off giving a new file its space until then.
- `deny FOLDER` closes the folder to the user that runs the suite, as mode
  000 does; on Windows, an entry of its access list denies that user
  listing it. It prints `closed`, or `open` where that user can still list
  it, as root can. `allow FOLDER` opens it again, and so does the end of
  the scenario.
- `hold FILE` leaves the file listed in its folder while no program can
  look at it, until the scenario ends. On Windows the file is marked for
  deletion while the harness keeps it open, and so is gone at the end.
  Elsewhere its folder can be listed and not searched, which holds every
  name in it: give FILE a folder of its own. Root looks past the mode.

The end of the scenario undoes what `deny` and `hold` still hold, the
latest first, also after a failed line. A change it cannot undo fails the
scenario.

```
fill hole 1048576 lab/data/sparse.bin
hardlink lab/data/plain.txt lab/data/hard.txt
symlink lab/data/link -> plain.txt
sync
deny lab/locked
stdout '\Aclosed\n\z'
varve storage add lab --slug work
allow lab/locked
```

The condition `[deny-closes]` holds where `deny` closes a folder to the
user that runs the suite, `[hold-holds]` where `hold` keeps a file from
being looked at, and `[folds-case]` where the disk of the scenarios' work
directories finds a name spelled in another case. The harness asks the
system, not Varve, in the folder where the work directories are made.

### `allocated`: space on disk without Varve

`allocated PATH` prints the space on disk of PATH and everything under
it, folders included and a hard-linked file once: what `du` reports on
Linux and macOS, and on Windows the allocation size of each entry.
`allocated -pattern PATH` prints it as `varve du` prints a size, escaped
to stand in a pattern, as in `8\.0 KiB`.

```
allocated lab/data
capture ALLOCATED stdout '\A([0-9]+)\n\z'
allocated -pattern lab/data
capture SIZE stdout
varve du lab/data
stdout ' +'$SIZE'$'
```

## Change the harness

A new script command or oracle is added by the scenario that first needs
it. The harness is `scenarios_test.go` (the suite and what a scenario gets),
`preflight_test.go` (what is refused before any scenario runs),
`commands_test.go` (the script commands), `fixtures_test.go` (the commands
that build a fixture) and `allocation_test.go` (`allocated`). `testdata/scenario-helpers`
holds the helpers scenarios share. `harness_test.go` tests them
against `testdata/standin`, a stand-in for `varve` that the tests build, so
that they hold whatever the real binary does; `scenarios/harness.txtar` uses
the commands that today's binary can show.
