# Path and placement errors

The CLI selects the sentence and recovery steps from the target as typed, its placement and the command.

## The invalid path sentence

| Server response and output | Sentence |
|---|---|
| Human output for `ls`, with `details.reason` equal to `not_in_inventory` ([`listEntries`](../api/listEntries.md#a-path-the-inventory-does-not-have)) | `no such path in the inventory in use: TARGET`. Use the target as typed, for example `no such path in the inventory in use: scratch:disk/delta`. |
| Human output for any other `INVALID_PATH` from `ls`, or a server refusal from another command | Use the operation’s message. |
| `-o json` | Return the operation’s entire error. |

For [invalid qualified targets](targets-forms.md#read-the-rest-of-a-qualified-target), the CLI supplies the sentence.

| CLI refusal | Sentence |
|---|---|
| Leading slash after a Filesystem slug | `TARGET is not a path in SLUG: after a Filesystem's slug the path has no leading /` |
| Drive-qualified path or a path beginning with a backslash after a Windows Filesystem slug | `TARGET is not a path in SLUG: after a Filesystem's slug the path is relative`. Give the same machine-path step for an absolute path or a single leading separator qualified by the Filesystem volume. Otherwise omit the step. |
| Relative path after a machine slug | `TARGET is not a path on MACHINE: after a machine's slug the path is absolute` |
| Machine alone where a path is required | `MACHINE: is a machine, not a path` |

When a write operand has a `..` after a possible link, use the [typed-path check for `..`](targets-local.md#check-a-typed-path-before-a-write).
In both cases WORD is the word as typed, without making it absolute. PATH is the absolute path on this machine after lexical cleanup.

| First component that stops inspection | Sentence and examples |
|---|---|
| A symbolic link | `WORD has a .. after the symbolic link LINK; without following the link it is PATH`. LINK is the absolute path of the first link on this machine. Examples: `hop/../pick has a .. after the symbolic link /data/hop; without following the link it is /data/pick` and `outer/inner/../pick has a .. after the symbolic link /data/outer; without following the link it is /data/outer/pick`. |
| A component the CLI could not inspect | `WORD has a .. after COMPONENT, which could not be checked for a link: REASON; as text it is PATH`. COMPONENT is its absolute path on this machine. Give the system’s own reason without calling the component a symbolic link. Example: `locked/sub/../pick has a .. after /data/locked/sub, which could not be checked for a link: permission denied; as text it is /data/locked/pick`. |

## Inherited tags after an unregistered path

Only `show` prints these lines. When `details.nearest_registered_path` is non-null, take the nearest registered path’s `effective_tags` from the one [`getPath` after the refusal](one-command-one-operation.md#one-read-after-a-refusal).
Print them after the steps as the `Tags:` line does.

1. In key order, print `key=value`, spaces and `(from slug:path)`, naming the path where the tag was set.
2. When `inherited` is false, that path is the nearest registered path itself.
3. Put two spaces before the first line’s label and indent subsequent values under the first. Example: `  Tags: project=atlas  (from work:atlas)`.

Every tag is inherited by the requested path, so each has its `(from slug:path)`. Print no lines if the nearest path has no effective tags or if `details.nearest_registered_path` is null.
Keep the [failure output](errors.md#print-a-text-error): standard error only, exit code 1.
With `-o json`, print only the error object.

## The missing storage sentence

| What failed to resolve | Sentence |
|---|---|
| STORAGE operand | `no Filesystem or Bucket is called "STORAGE"` |
| `HEAD` of a target | `no machine, Filesystem or Bucket is called "HEAD"` |
| Path on a machine | `PATH is not in a Filesystem of this record`. PATH is the absolute path alone on the record’s own machine, or `machine:/path` on another. |
| Path on this machine [refused through a server](targets-scope.md#place-an-unmapped-local-path-through-a-server) | `PATH is a path on this machine, and nothing here says which Filesystem of the record it is in`. PATH is the absolute path. |
| URI | `URI names no Bucket of this record` |

## Steps for a disk outside the record

For a path on the record’s own machine, choose the first step from the table.

| Condition on that machine path | First step |
|---|---|
| Existing folder reached without symbolic links; its mount can be looked up as `storage add` needs | `to add its disk: varve storage add ` followed by the path. |
| Such a folder, but the mount cannot be looked up | `storage add cannot add its disk: the mount it is on cannot be looked up on this machine`. This is an explanation without a command. |
| Path missing, a file, a symbolic link, reached through a link, or the CLI cannot inspect it through a server | `to see this machine's disks: varve machine mounts`. Omit `storage add`: it would refuse the path. |

Only after the add step, `ls`, `du` and `patterns` print two more lines in order.

1. Print `then, to read it live: retry your command`. Append ` with --live in place of --refresh` if the command requested a refresh.
2. Print `optional, for faster repeat or offline reads: varve inventory create SLUG`.

Through a server with `VARVE_MACHINE` naming another machine than the server's own, the disk added is one of that machine, which no server reads live ([*A disk of the machine VARVE_MACHINE names*](#a-disk-of-the-machine-varve_machine-names)). Print instead:

1. `then, to list it on this machine: varve inventory create SLUG`.
2. `then, to read it from that inventory: retry your command without --live or --refresh`.

## Steps for a missing Bucket URI

1. For an address that can be printed in full and supports live listing without credentials, `ls`, `du` and `patterns` first print `to read a public Bucket once: varve COMMAND --anonymous URI`, retaining the requested prefix.
2. For a URI, print `to add it: varve storage add ` followed by its URI without the key. Only for `s3://`, append ` --s3-region REGION`: only the user knows the required region.
3. After the add step, those three commands print the same [retry and optional inventory steps](#steps-for-a-disk-outside-the-record).
4. For those commands on an S3 directory bucket, replace the retry and optional inventory steps with `to use a listing made elsewhere: varve inventory import --help`.

## The bare storage name step

For a machine path or a path on this machine refused through a server, apply [the other-spelling check](targets-forms.md#suggest-the-other-spelling-after-a-refusal).
The TARGET must be a bare word with no `:` or `/`, with nothing at its local path.
The [`getStorage` after the refusal](one-command-one-operation.md#one-read-after-a-refusal) must identify that word as a recorded Filesystem or Bucket slug or ID.

After the other steps, print `to read the storage WORD: ` followed by the command with `:` after the word.
Example: `varve du archive -d 1` gives `to read the storage archive: varve du --depth 1 archive:`. Reconstruct the command in this order.

1. Write `varve` and the connection flags, which always follow `varve`.
2. Write the command name, then the remaining typed flags in name order. Use long names and the values as typed. Write an enabled switch by name alone, a disabled one as `--NAME=false`.
3. Add `--` if typed, then the operands with the target substitution.

Omit the step if a typed word’s user information prints as `[redacted]`.
Also omit it for SRC or DST of `relink`. A root cannot be relinked (`PATH_IS_ROOT`) and no path can be relinked to the root of its storage (`INVALID_REQUEST`).

## The machine path step

For [an invalid qualified target](#the-invalid-path-sentence), print this step when an absolute path follows a Filesystem slug.
Also print it for a single leading separator qualified by its Windows volume.
Print `if you meant the machine's path: MACHINE:REST`. MACHINE is the slug of the Filesystem's machine.

## The parent component step

If a `..` follows a symbolic link or a component that cannot be inspected, print this step after [the sentence](#the-invalid-path-sentence).
The step is advice, not a command: `to name the folder you mean: type its path without ..`.

## A missing path on disk

When a live Filesystem read by `ls` or `patterns` finds the path missing, print `no such path on disk: TARGET`.
Give the same parent folder step as [du](commands/du.md).

## The live read after a missing inventory entry

For `ls` with `not_in_inventory`, apply the [live-listing step](errors-inventories.md#the-live-listing-step) of `INVENTORY_REQUIRED`.
Only where that storage qualifies for `to list this folder live`, print `to read it live: varve ls TARGET --live`.
Use the TARGET of the sentence.
Where the path is below a folder on another disk, refuse it as [other disks](output-coverage.md#other-disks) has it instead: a live read of this storage does not reach it.

## The missing machine sentence

When the caller requested the record's own machine and `details.machine` is null, print `this record has no machine yet`.
When the caller requested, through an endpoint, the machine `VARVE_MACHINE` names and the record does not have it, print `the machine MACHINE that VARVE_MACHINE names is not recorded yet`.
Otherwise print `no machine is called "MACHINE"`.

## The other machine sentence

For a machine operand, print `MACHINE is not the machine this record is on`.
For the disk, print `SLUG is a disk of the machine MACHINE, not of the one this record is on`.

## Reading a disk on another machine

For a live `ls`, `du` or `patterns` when an inventory is in use, print `to read it from its inventory: leave out --live`.
No server reads the disk: the client reads it on the machine that has it, and sends what it read ([*Reading storage on the client or the server*](one-command-one-operation.md#reading-storage-on-the-client-or-the-server)).
So for a live `ls`, `du` or `patterns` with no inventory in use, for their `--refresh` on any machine but the disk's, and for `inventory resume` of a Filesystem, print `to list it on MACHINE: varve inventory create SLUG`, with the slug of the disk's machine and the Filesystem's slug.
For `refresh` and `inventory create`, print `to run it on MACHINE: ` and the command as it was typed, its TARGET written as `SLUG:path` and its STORAGE as `SLUG`.
No step gives a command that writes the marker of MACHINE's disk: `storage add` run from this shell checks and marks this machine's disk, which can be another disk at the same path.
Through an endpoint, when `VARVE_MACHINE` names a machine that is neither MACHINE nor the server's own, and the folder at the Filesystem's path on this machine is the top of a mount that holds no marker, print `only MACHINE, the machine that has it, can write its marker` before it. Otherwise print nothing about the marker.
With the variable unset, a Filesystem that requires its marker is refused [as a disk that is not found here](#a-disk-that-is-not-found-while-varve_machine-is-unset) instead.

### A disk of the machine VARVE_MACHINE names

Through an endpoint, a Filesystem of the machine `VARVE_MACHINE` names is a disk of this machine ([*The machine a command runs on*](one-command-one-operation.md#the-machine-a-command-runs-on)). Its refusals say so instead:

| Command | Sentence and step |
|---|---|
| `ls`, `du` and `patterns` read live | `SLUG is a disk of this machine, which varve does not read live through a server yet`, then `to read it from its inventory: leave out --live` when one is in use, else `to list it on this machine: varve inventory create SLUG`. |
| `storage write-marker` | `the server does not write the marker of SLUG, a disk of this machine`, then `to write it on this machine: varve storage add PATH --mount-only --write-marker`: a folder add would take the disk that holds the folder an unplugged disk leaves at PATH. |
| `storage edit` that moves it | `SLUG is a disk of this machine, which varve does not move through a server yet`. No step. |
| `ls`, `du` and `patterns` with `--refresh` whose step would read it live | The step is `to list it on this machine: varve inventory create SLUG`, in place of `to read it live`. |
| Any other | `SLUG is a disk of this machine, and PATH here is not the top of a mount that holds it`, then `to see this machine's disks: varve machine mounts`. |

`refresh`, `inventory create`, `machine refresh` and `ls`, `du` and `patterns` with `--refresh` refuse such a Filesystem before any request when the folder at its path here is not found as the Filesystem is recorded: `STORAGE_UNREACHABLE`, made by the command line, with the reason the server gives for a disk of its own.

| Found at its path here | `reason` | Sentence and step |
|---|---|---|
| Not the top of a mount, or nothing to open | `not_a_mount` | `SLUG cannot be reached: PATH on this machine is not the top of a mount`, then `to see this machine's disks: varve machine mounts`. |
| No marker, and the Filesystem requires one (`marker_required`) | `marker_missing` | `SLUG cannot be reached: it requires its marker, and PATH on this machine holds none`, then `to use it: mount the disk that holds its marker at PATH, then run the command again`, `to use another disk in its place: write the line ID alone into the file .varveio-fs at its top, then run varve storage add PATH` and `to see this machine's disks: varve machine mounts`. |
| Another Filesystem's marker | `marker_mismatch` | `SLUG cannot be reached: its disk has another Filesystem's marker`, then `to use it: mount the disk that holds its marker at PATH, then run the command again` and `to see the Filesystem the marker names: varve storage show ID`. |
| A marker that cannot be read | `marker_unreadable` | `SLUG cannot be reached: its marker cannot be read: ` and the marker's path, then `if it is its disk: make .varveio-fs at the top of PATH a plain file that holds the line ID alone, then run the command again` and `to see this machine's disks: varve machine mounts`. |

An item of `machine refresh` words its error by its `reason`, as for a disk of the server's machine ([*The unreachable storage sentence*](errors-storage.md#the-unreachable-storage-sentence)), and keeps the `request_id` of a refusal the server answered.

### A disk that is not found while VARVE_MACHINE is unset

Through an endpoint with `VARVE_MACHINE` unset, nothing says which machine the command runs on: the disk can be missing here, or be on another machine.
So `refresh` and `inventory create` of a Filesystem of another machine than the server's, which requires its marker (`marker_required`) and has a path that is absolute on this machine, refuse before any request that reads or lists it when its marker is not found at that path.
The refusal has the `STORAGE_UNREACHABLE`, `reason` and sentence of the [table above](#a-disk-of-the-machine-varve_machine-names), but for `marker_mismatch`: `SLUG cannot be reached: the disk at PATH on this machine has another Filesystem's marker`.
Its steps are the same for every reason and hold on either machine. None writes a marker, since what is at PATH can be another machine's own disk:

1. Print `only MACHINE, the machine that has it, can read it`.
2. Print `to use it: mount the disk that holds its marker at PATH, then run the command again`.
3. For `refresh` of a registered path below the root without `--max-entries` and `--max-duration`, when the Filesystem has an inventory in use, print `to read it from its inventory, if this is another machine: add --inventory INVENTORY, or set VARVE_MACHINE to this machine's slug`, INVENTORY the one in use.
   Otherwise print `to name the machine this command runs on: VARVE_MACHINE=SLUG`, as written.

`refresh` with `--inventory`, or of a path below the root with live listing off, reads the inventory on the server and looks for no disk.

## The sentence for the root of a storage

| Command | Sentence and step |
|---|---|
| `relink` | Print `SLUG: is the root of SLUG and is not relinked`. Give no step. |
| Otherwise | Print `SLUG: is the root of SLUG and goes when the storage is removed`. Use the storage removal step in the [error entry](../../cli/errors/PATH_IS_ROOT.yaml). |

## The unmapped local path steps

For a path on this machine refused through a server, print three steps in order. None is a command.

1. Print `to name it in the record: SLUG:path`, as written.
2. Print `to map it: VARVE_PATH_MAP=`, followed by the PATH of the sentence and `=SLUG:path`. Omit this step if PATH prints with [a part hidden](errors.md#what-a-message-hides).
3. Print `to name the machine this command runs on: VARVE_MACHINE=SLUG`, as written.

## The local filename step

For the `HEAD` of a target, apply this step when the whole word names an existing entry relative to the working directory.
Print `to name the file here: `. If the [preceding step](#the-bare-storage-name-step) prints, place this step after it.
Use the [same command reconstruction](#the-bare-storage-name-step), adding `./` before the word.
For `varve show run:1`, the step reads `to name the file here: varve show ./run:1`.
