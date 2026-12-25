# varve storage add: rules

This is the one command that checks a flag against the kind of storage. The operand's form identifies the kind before any request.

## Check flags against the operand

These four [command-line mistakes](../errors.md#command-line-mistakes) all give exit 2. The command sends no request for any of them.

| Mistake | What the command rejects |
|---|---|
| A flag's `for` does not match the operand's form | The mistake is `--NAME cannot be used with a path`, or `with s3://`, `with gs://`, `with az://`, according to the form. |
| Missing region | An `s3://` operand without --s3-region. |
| Key in the operand | A URI with a key. |
| Malformed region | Without --endpoint-url, a --s3-region not shaped like an AWS region. |

Everything else about a flag's value is the operation's to refuse.

## Check the endpoint host

The command line refuses no host of an `http` endpoint and asks for no flag.
The flag --allow-http-host applies to the endpoint of Varve's own server and has no part in this check.

Whatever the scheme, the operation refuses the following hosts as `INVALID_REQUEST` ([`NewS3Bucket.endpoint_url`](../../api/schemas/NewS3Bucket.md#endpoint_url)).
It checks a host outside ASCII as IDNA maps it.

- A link-local or unspecified address (`169.254.0.0/16`, `fe80::/10`, `0.0.0.0`, `::`).
- The instance metadata service's IPv6 address `fd00:ec2::254`.
- A numeric address in a form other than its canonical one (`2852039166`, `0xa9fea9fe`, `0251.0376.0251.0376`, `169.254.169.254.`).

## Choose the addressing style

When neither --s3-path-style nor --no-s3-path-style was supplied, the command sends no `settings.path_style`.
With that field omitted, the operation addresses a new Bucket in the URL path if its endpoint uses `http` and its host is not loopback ([`NewS3Bucket.path_style`](../../api/schemas/NewS3Bucket.md#path_style)).
For that default, `storage show` prints `Path style: yes`. A signed request then goes to the host that was typed.

## Report an unencrypted endpoint

For a Bucket read with credentials, the note applies when `settings.endpoint_url` has scheme `http`, whatever host it names, and `anonymous` is false.
Whether the Bucket was added or was there already, print one note on standard error after what is printed.

`note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network`

Print the step `endpoint: ENDPOINT` on the line under it.
ENDPOINT is `settings.endpoint_url` as stored (`  endpoint: http://minio.lab.example:9000`).
What a reader on the network has is in [`NewS3Bucket.endpoint_url`](../../api/schemas/NewS3Bucket.md#endpoint_url).

`storage show` prints the same note.
A command that sends the Bucket's credentials to the endpoint prints the same note once in a run of varve, on standard error.
The following commands print the note under that rule, each as its own notes say.

- [`ls`](ls.md) with a live listing, or [`ls`](ls.md), [`du`](du.md) and [`summary`](summary.md) with `--refresh`.
- [`refresh`](refresh.md#report-credentials-sent-over-http).
- [`register`](register.md), [`edit`](edit.md) and [`tag`](tag.md) for a first reading that is live.
- [`inventory create`](inventory-create.md) and [`inventory resume`](inventory-resume.md).

Such a command prints the note only when it sent or tried to send a request carrying those credentials.
A Bucket added with --anonymous is read without credentials and never gets the note.
These commands print the note only when attempting a credentialed provider request.
With `-o json` the command omits the note ([*Text for people*](../output-terminal.md#notes-and-warnings)). The scheme is in `settings.endpoint_url`.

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
For a Bucket URI, send `kind: bucket`. Choose `protocol` by the start of the operand.

| Operand begins with | Protocol |
|---|---|
| `s3://` | `s3` |
| `gs://` | `gcs` |
| `az://` | `azure_blob` |

Send `settings.bucket` for S3 and GCS. For Azure, send `settings.storage_account` and `settings.container`.
A key after the bucket or container is [a command-line mistake](#check-flags-against-the-operand).

Any other word is a PATH (including `file://`).
Send `kind: filesystem` and absolute `settings.path`, with no provider.

## A disk of another machine

`--machine MACHINE` names the machine PATH is on. The command reads it with `getMachine` and sends its ID as `settings.machine_id`.
A `--machine` that is empty is a mistake of the command line, with exit 2 and no request. So is a value that, without one `:` at its end, is `.`, `..` or `-` or holds a `/` or a `:`.
Any other value goes to `getMachine`, even one that is no slug or ID, such as `bad name`. When the record has no such machine, the command fails with `MACHINE_NOT_FOUND` and exit 1.
When MACHINE is the record's own machine (`own_machine` of `getRecord`), the command checks nothing of the disk itself: it sends the request its other flags make, with that ID.

For any other machine the server reads nothing of the disk, so the command checks it on the machine it runs on, before `addStorage`:

1. Read PATH as a folder reached through no symbolic link, opened one component at a time. A PATH that names no folder so, or one through a symbolic link, is `INVALID_REQUEST` with `field` `settings.path`; one that is there and cannot be opened, as for want of permission, is `UNAVAILABLE`. Where this machine cannot look up mounts, the failure is `NOT_IMPLEMENTED` with `mount_check_skipped: true`.
2. PATH must be the top of its mount. Otherwise the failure is `NOT_A_MOUNT`, with `path`, `mount_path` and `path_in_mount`.
3. Read the marker `.varveio-fs` at PATH. With none, go on.
   A marker that names the Filesystem of MACHINE recorded at PATH, read with `getStorage`, is that disk's own: go on.
   Any other is `MARKER_CONFLICT` with the details [`addStorage`](../../api/addStorage.md#the-marker-at-the-mount-top) gives. The reason is `unreadable`, `unknown_id`, `other_machine` for a Filesystem of another machine than MACHINE, or `recorded_elsewhere` for one of MACHINE at another path.

Each of these failures is made by the command line, with exit 1, and nothing is sent to `addStorage`.
When PATH is the top of a Mac's boot disk, the command also reads that disk's [boot volume group](../../../openapi/components/schemas/BootVolumeGroup.yaml) and sends it as `settings.boot_volume_group`. A group it cannot read or verify is `UNAVAILABLE`, and nothing is sent to `addStorage`.
The command sends PATH as `settings.path` as the steps read it, and sends no `settings.write_marker`, no `settings.mount_only` and no `refresh`: such a Filesystem registers nothing.
`--machine` and `--no-refresh` exclude each other, whichever machine MACHINE is: one rule, checked before any request says whose machine it is.
A disk of another machine has no first reading to leave out. To add a folder of the server's own machine without its first reading, leave `--machine` out.

With `--write-marker`, after `addStorage` answers, the command writes the marker of the Filesystem it answered at PATH.
It writes it as [`writeStorageMarker`](../../api/writeStorageMarker.md) does on the server: staged and synced, then published without replacing any file, on the mount step 2 found.
The marker line reports what it did as [The marker line](#the-marker-line) says, from a `marker` it makes:

| What it found or did | `outcome` |
|---|---|
| Step 3 found that Filesystem's own marker | `present` |
| It created the marker | `written` |
| A file took the name first that holds that Filesystem's ID | `present` |
| Anything else stopped the write: another file took the name, PATH is no longer the top of that mount, or the file could not be created | `failed`, with `error` a `MARKER_CONFLICT` of the reason `not_writable` |

A `failed` outcome leaves the Filesystem added and exits 1. The record is not changed by the write: `marker_required` stays false.
With `-o json` the command prints the answer of `addStorage` with that `marker` in place of the null one.

A later command run on this machine with an endpoint places a path on this disk by the marker, whichever machine the Filesystem is of ([*Place an unmapped local path through a server*](../targets-scope.md#place-an-unmapped-local-path-through-a-server)).
A Filesystem of another machine is placed by its marker only; restore its disk at the same PATH.

## The Added line

For an existing storage, print `Filesystem STORAGE is already added` or `Bucket STORAGE is already added`, according to its kind.
Use the slug for STORAGE. For a Filesystem without one, print [the address of its root](../targets-display.md#print-a-path-in-text), as in `Added Filesystem mac:/System/Volumes/Data`.
Without --slug a Filesystem gets no slug, whatever its mount point is called.

## The storage details

Use the lines of `storage show` for the returned `storage`, as newly added or as it already was.
For a Bucket, `Protocol:`, `URI:`, `Region:` and the other protocol settings show what the command received and what it found.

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
