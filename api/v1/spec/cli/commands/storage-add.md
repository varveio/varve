# varve storage add: rules

This is the one command that checks a flag against the kind of storage. The operand's form identifies the kind before any request.

## Check flags against the operand

These four [command-line mistakes](../errors.md#command-line-mistakes) all give exit 2. The command sends no request for any of them.

| Mistake | What the command rejects |
|---|---|
| A flag's `for` does not match the operand's form | The mistake is `--NAME cannot be used with a path`, or `with s3://`, `with gs://`, `with az://`, `with vercel://`, according to the form. |
| Missing region | An `s3://` operand without --s3-region. |
| Key in the operand | A URI with a key. |
| Malformed region | Without --endpoint-url, a --s3-region not shaped like an AWS region. |

Everything else about a flag's value is the operation's to refuse.

## Check the endpoint host

The command line refuses no host of an `http` endpoint and asks for no flag.
The flag --allow-http-host applies to the endpoint of Varve's own server and has no part in this check.

Whatever the scheme, the operation refuses the following hosts as `INVALID_REQUEST` ([`BucketOptions`, `endpoint_url`](../../api/schemas/BucketOptions.md#endpoint_url)).
It checks a host outside ASCII as IDNA maps it.

- A link-local or unspecified address (`169.254.0.0/16`, `fe80::/10`, `0.0.0.0`, `::`).
- The instance metadata service's IPv6 address `fd00:ec2::254`.
- A numeric address in a form other than its canonical one (`2852039166`, `0xa9fea9fe`, `0251.0376.0251.0376`, `169.254.169.254.`).

## Choose the addressing style

When neither --s3-path-style nor --no-s3-path-style was supplied, the command sends no `options.path_style` unless an alias URI implies one (for example, `t3://` and `tigris://` imply `path_style: false`).
With that option omitted, the operation addresses a new Bucket at an --endpoint-url in the URL path ([`BucketOptions`, `path_style`](../../api/schemas/BucketOptions.md#path_style)).
For that default, `storage show` prints `Path-style addressing: yes`. A signed request then goes to the host that was typed.

## Report an unencrypted endpoint

For a Bucket read with credentials, the note applies when `options.endpoint_url` has scheme `http`, whatever host it names, and `anonymous` is false.
Whether the Bucket was added or was there already, print one note on standard error after what is printed.

`note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network`

Print the step `endpoint: ENDPOINT` on the line under it.
ENDPOINT is `options.endpoint_url` as stored (`  endpoint: http://minio.lab.example:9000`).
What a reader on the network has is in [`BucketOptions`, `endpoint_url`](../../api/schemas/BucketOptions.md#endpoint_url).

`storage show` prints the same note.
A command that sends the Bucket's credentials to the endpoint prints the same note once in a run of varve, on standard error.
The following commands print the note under that rule, each as its own notes say.

- [`ls`](ls.md) with a live listing, or [`ls`](ls.md), [`du`](du.md) and [`patterns`](patterns.md) with `--refresh`.
- [`refresh`](refresh.md#report-credentials-sent-over-http).
- [`register`](register.md), [`edit`](edit.md) and [`tag`](tag.md) for a first reading that is live.
- [`inventory create`](inventory-create.md) and [`inventory resume`](inventory-resume.md).

Such a command prints the note only when it sent or tried to send a request carrying those credentials.
A Bucket added with --anonymous is read without credentials and never gets the note.
These commands print the note only when attempting a credentialed provider request.
With `-o json` the command omits the note ([*Text for people*](../output-terminal.md#notes-and-warnings)). The scheme is in `options.endpoint_url`.

## When to print the registration note

With `table`, print the note `no paths registered yet` after the storage's lines in these cases:

| Storage in the answer | Condition for the note in table output |
|---|---|
| Newly added | The answer has no `registration_result`. |
| Already added | The answer has no `registration_result` and `listPaths` would list no path. A registered root counts. |

With the note, print [the step to see what is in `SLUG:`](../output-terminal.md#the-step-to-see-what-is-in-a-folder) when present, then `to register a path: varve register <SLUG:PATH>`.
SLUG: is the address of the storage's root as the first line prints it.
Print the note and its steps on standard error after everything else the command prints there.
With `-o json` the command omits the note.

## The storage operand

Apply the [address checks](../targets-uris.md#recognize-a-scheme) before mapping the operand.
A word that begins with the scheme of a [protocol](../../../openapi/components/schemas/Protocol.yaml) or one of its aliases (`Protocol.aliases`) in lowercase is a Bucket URI: `s3://BUCKET`, `gs://BUCKET`, `az://ACCOUNT/CONTAINER`, `vercel://STORE`, `t3://BUCKET`, `tigris://BUCKET`, `b2://BUCKET` or `r2://BUCKET`.
For an alias URI, the CLI expands static defaults offline and, when the alias requires reader-side discovery (`r2://` without `--endpoint-url`, or `b2://` without `--s3-region` or `--endpoint-url`), resolves the endpoint on the machine running the command before sending the canonical `uri` and merged `options`.
Send canonical `uri` without a `/` at its end.
The option flags typed, merged with any options implied or resolved from an alias URI, give `options`, and the pricing flags `pricing_settings`. With none of either, send no such member.
A key after the bucket, container or store is [a command-line mistake](#check-flags-against-the-operand).

Any other word is a PATH (including `file://`).
Send it as `filesystem.path`, absolute.

## A disk of another machine

`--machine MACHINE` names the machine PATH is on. The command reads it with `getMachine` and sends its ID as `filesystem.machine_id`.
Without the flag, a PATH is on the machine that `VARVE_MACHINE` names, when the variable is set and not empty; the flag wins over it, and a URI ignores it.
Through an endpoint, a machine the variable names that is not the server's own is added by the top of PATH's mount instead ([A disk of the machine VARVE_MACHINE names](#a-disk-of-the-machine-varve_machine-names)).
A `--machine` that is empty is a mistake of the command line, with exit 2 and no request. So is a value of the flag or the variable that, without one `:` at its end, is `.`, `..` or `-` or holds a `/` or a `:`.
Any other value goes to `getMachine`, even one that is no slug or ID, such as `bad name`. When the record has no such machine, the command fails with `MACHINE_NOT_FOUND` and exit 1; only a slug that `VARVE_MACHINE` gives through an endpoint is added as a new machine instead.
The variable is the caller's word for the machine it runs on, as the flag is: the command checks the disk here the same way.
When MACHINE is the record's own machine (`own_machine` of `getRecord`), the command checks nothing of the disk itself: it sends the request its other flags make, with that ID.

For any other machine the server reads nothing of the disk, so the command checks it on the machine it runs on, before `addStorage`:

1. Read PATH as a folder reached through no symbolic link, opened one component at a time. A PATH that names no folder so, or one through a symbolic link, is `INVALID_REQUEST` with `field` `filesystem.path`; one that is there and cannot be opened, as for want of permission, is `UNAVAILABLE`. Where this machine cannot look up mounts, the failure is `NOT_IMPLEMENTED` with `mount_check_skipped: true`.
2. PATH must be the top of its mount. Otherwise the failure is `NOT_A_MOUNT`, with `path`, `mount_path` and `path_in_mount`.
3. Read the marker `.varveio-fs` at PATH. With none, go on.
   A marker that names the Filesystem of MACHINE recorded at PATH, read with `getStorage`, is that disk's own: go on, and send its ID as `filesystem.marker_id`, so that the Filesystem requires its marker from then on.
   Any other is `MARKER_CONFLICT` with the details [`addStorage`](../../api/addStorage.md#the-marker-at-the-mount-top) gives. The reason is `unreadable`, `unknown_id`, `other_machine` for a Filesystem of another machine than MACHINE, or `recorded_elsewhere` for one of MACHINE at another path.

Each of these failures is made by the command line, with exit 1, and nothing is sent to `addStorage`.
When PATH is the top of a Mac's boot disk, the command also reads that disk's [boot volume group](../../../openapi/components/schemas/BootVolumeGroup.yaml) and sends it as `filesystem.boot_volume_group`. A group it cannot read or verify is `UNAVAILABLE`, and nothing is sent to `addStorage`.
The command sends PATH as `filesystem.path` as the steps read it, and sends no `filesystem.write_marker`, no `filesystem.mount_only` and no `refresh`: such a Filesystem registers nothing.
`--machine` and `--no-refresh` exclude each other, whichever machine MACHINE is: one rule, checked before any request says whose machine it is.
A disk of another machine has no first reading to leave out. To add a folder of the server's own machine without its first reading, leave `--machine` out, with `VARVE_MACHINE` unset or naming that machine.

When `addStorage` answers a Filesystem recorded before that requires its marker, and step 3 found none, the disk is not known to be the Filesystem's. The command refuses with `STORAGE_UNREACHABLE` and the reason `marker_missing`, worded as for [a read of that disk](../errors-paths.md#a-disk-of-the-machine-varve_machine-names), registers nothing and writes no marker, also with `--write-marker`.
To use a new disk in its place, first put the marker there by hand: a file `.varveio-fs` that holds the Filesystem's ID and nothing else.

With `--write-marker`, after `addStorage` answers, the command writes the marker of the Filesystem it answered at PATH.
It writes it as [`writeStorageMarker`](../../api/writeStorageMarker.md) does on the server: staged and synced, then published without replacing any file, on the mount step 2 found.
The marker line reports what it did as [The marker line](#the-marker-line) says, from a `marker` it makes:

| What it found or did | `outcome` |
|---|---|
| Step 3 found that Filesystem's own marker | `present` |
| It created the marker | `written` |
| A file took the name first that holds that Filesystem's ID | `present` |
| Anything else stopped the write: another file took the name, PATH is no longer the top of that mount, or the file could not be created | `failed`, with `error` a `MARKER_CONFLICT` of the reason `not_writable` |

A `failed` outcome leaves the Filesystem added and exits 1. After `written` or `present`, unless the Filesystem requires its marker already, the command calls `addStorage` again with PATH, the machine, the boot volume group and the marker's ID as `filesystem.marker_id`, so that the Filesystem requires its marker from then on (`marker_required`).
When that call fails, the command exits 1 with its error, after the note `the marker PATH/.varveio-fs is there, but the record does not say yet that SLUG requires it` and the step `to record it: run the command again`.
With `-o json` the command prints the answer of the first `addStorage` with that `marker` in place of the null one, and the `storage` of the second answer when there was one.

A later command run on this machine with an endpoint places a path on this disk by the marker, whichever machine the Filesystem is of ([*Place an unmapped local path through a server*](../targets-scope.md#place-an-unmapped-local-path-through-a-server)), or with `VARVE_MACHINE` naming its machine, by the Filesystem's path ([*Place a local path on the machine VARVE_MACHINE names*](../targets-scope.md#place-a-local-path-on-the-machine-varve_machine-names)).
A Filesystem of another machine is placed by its marker only; restore its disk at the same PATH.

## A disk of the machine VARVE_MACHINE names

Through an endpoint, without `--machine`, when `VARVE_MACHINE` names another machine than the server's own ([*The machine a command runs on*](../one-command-one-operation.md#the-machine-a-command-runs-on)), PATH may be any folder of this machine.
The command adds the disk PATH is on, by the top of its mount, as a Filesystem of that machine:

1. Find the mount PATH is on, opening each of its components from the root and following no symbolic link: its top, and PATH's path within it as the lookup verified it. Both may be spelled otherwise than PATH, as through a firmlink on macOS or on a disk that ignores case. A PATH the lookup does not reach whole, a folder that is not there or is reached through a symbolic link, is `INVALID_REQUEST` with `field` `filesystem.path`: the folder above it is on another disk. With `--mount-only`, PATH itself must be the top. A lookup that fails, such as one that cannot verify the mount PATH is on, is `UNAVAILABLE`, `PATH could not be opened on this machine: …`; only on a platform with no mount lookup does the command go on to check PATH as the top in step 2.
2. Check that top as [A disk of another machine](#a-disk-of-another-machine) checks PATH, steps 1 to 3, against that machine, or any machine when the record does not have it yet. The top must be the top of the mount step 1 found. The marker is read as the top is opened, but the mount decides first: another mount there, or none, is `UNAVAILABLE`, `the mounts changed while the Filesystem was added; try again`, whatever marker was read, as the server refuses a folder of its own. A top that can no longer be opened is `UNAVAILABLE`, `the top of the mount at PATH could not be opened`, as the server refuses it too. A failure stops the command before anything is written.
3. When the record does not have the machine, call `addMachine` with the slug the variable gives. A variable that holds an ID is `MACHINE_NOT_FOUND`. When `addMachine` finds the machine recorded already, read `getRecord` again: when another client made it the server's own meanwhile, refuse with `MACHINE_CONFLICT`, its `machine_id`, made by the command line, `SLUG became the server's own machine while this command ran, so this machine's disk is not added to it; nothing was added`, and the step `to add the folder as a disk of the server's machine: run the command again`.
4. Call `addStorage` with the top as `filesystem.path`, the machine's ID as `filesystem.machine_id` and, for a Mac's boot disk, its boot volume group as `filesystem.boot_volume_group`, and the ID of its own marker found in step 2 as `filesystem.marker_id`, without `refresh`, `filesystem.mount_only` and `filesystem.write_marker`.
5. When PATH is below the top, call `registerPath` for its path within the mount found in step 1, with `refresh: false` under `--no-refresh`, and take its first measurement on this machine ([*The first measurement on the client*](../one-command-one-operation.md#the-first-measurement-on-the-client)) of the disk checked in step 2, as the Filesystem `addStorage` answered requires it: the measurement is refused, and the registration stands unmeasured, when the top is no longer that directory on that mount and volume, holding the marker it held or none.
   The answer of `registerPath`, after that measurement, is the `registration_result` of the answer printed.
6. With `--write-marker`, write the marker at the top as [A disk of another machine](#a-disk-of-another-machine) says.

The add and the registration are separate requests, not one: when the registration fails, the Filesystem stays added and the command exits 1.
When the server refused the registration (an error object of a 4xx status), the note is `ADDRESS was added; its folder PATH is not registered`, with `to register it: varve register ADDRESS:PATH`, which registers and measures it.
On any other failure, such as an answer that did not arrive, whether it is registered is not known, and a repeat of `register` would find it registered and measure nothing: the note is `ADDRESS was added; whether its folder PATH is registered is not known`, with `to see whether it is: varve show ADDRESS:PATH`, `if it is, to measure it: varve refresh ADDRESS:PATH` and `if it is not, to register and measure it: varve register ADDRESS:PATH`.
Under `--no-refresh` no step measures it: the register step is `varve register ADDRESS:PATH --no-refresh`, `if it is not, to register it` in the second note, which has no refresh step.
The Filesystem records no volume ID, and requires its marker only once step 2 found it or step 6 wrote it.

## The Added line

For an existing storage, print `Filesystem STORAGE is already added` or `Bucket STORAGE is already added`, according to its kind.
Use the slug for STORAGE. For a Filesystem without one, print [the address of its root](../targets-display.md#print-a-path-in-text), as in `Added Filesystem mac:/System/Volumes/Data`.
Without --slug a Filesystem gets no slug, whatever its mount point is called.

## The storage details

Use the lines of `storage show` for the returned `storage`, as newly added or as it already was.
For a Bucket, `Protocol:`, `URI:`, `Region:` and its other options and pricing settings show what the command received and what it found.

For example, `varve storage add s3://example-archive --s3-region eu-west-1 --slug archive` prints `Added Bucket archive`.
Then come `Address: archive:`, `Slug: archive`, `ID: bk_…`, `Kind: bucket`, `Protocol: s3`, `URI: s3://example-archive` and the remaining details.

## The registration line

After the details, print the [corresponding register receipt](../../../cli/commands/register.yaml) for a non-null `registration_result`. Omit it otherwise.

## The marker line

After any registration receipt, use the table when `marker` is not null. Otherwise print no marker line.

| Marker result | Receipt |
|---|---|
| `written` | `Wrote marker PATH` |
| `present` | `Marker already at PATH` |
| `failed` | Warn with `the marker was not written: ` and `marker.error.message`. |
