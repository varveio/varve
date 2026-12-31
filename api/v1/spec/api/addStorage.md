# addStorage: rules

An add request identifies a local disk or import-only external Filesystem by `filesystem`, or a Bucket or remote Filesystem (such as `hdfs://NAMESERVICE`) by `uri`. It gives exactly one of the two: neither, or both, is `INVALID_REQUEST`. It can add a storage or match one already in the record.

## What it touches

Adding a Bucket, a remote Filesystem, or an import-only external Filesystem writes the record and nothing else. By default, Varve contacts no provider and reads nothing.
With `lookup_location: true`, Varve reads GCS metadata or the S3 region ([`CreateStorageRequest.lookup_location`](schemas/CreateStorageRequest.md#lookup_location)).
For a Bucket of any other protocol with lookup requested, Varve makes no lookup, keeps the stated settings and reports `location_lookup_skipped: true`.

Adding a local disk Filesystem reads the mount table and the marker at the top of the mount.
Varve inspects the folder and takes its first observation as [`registerPath`](registerPath.md) describes.
It lists nothing else, and it writes to the disk only when `write_marker` asks for the marker.

Adding a Filesystem of another machine writes the record and nothing else ([A Filesystem of another machine](#a-filesystem-of-another-machine)).

## Which storage it is

Varve settles which storage it is before choosing a slug or applying a default.
For a local disk Filesystem, find the mount of the server's machine that holds `filesystem.path`. See [*Placing a machine's path* in `FilesystemSettings`](schemas/FilesystemSettings.md).
The Filesystem is already recorded when one on that machine has the mount's top as its `path`.
For a Filesystem of another machine, `filesystem.path` is the mount's top, and the Filesystem is already recorded when one of that machine has it as its `path`.

For an import-only external Filesystem (`filesystem.external_uri`), Varve checks that the URI carries a valid scheme with no embedded credentials, query string, or fragment, and never connects to it. A `file` URI is a folder of a machine and gives `INVALID_REQUEST` with the field `filesystem.external_uri`. It is identified by its URI.

The scheme of `uri` says a Bucket's or remote Filesystem's protocol, and the rest of it names the storage by the parts its protocol's address lists.
A `uri` whose scheme no protocol of this server has, whose parts do not match, or that goes on to name a key or path is `INVALID_REQUEST` with the field `uri`. One `/` may end it.
So is a Bucket whose name, container or account has a `:` or a percent-encoded character, which can be a credential or a port. The message does not repeat it.
A colon is taken in one case: `s3://TENANT:BUCKET`, the bucket of a tenant of a Ceph gateway, with an `options.endpoint_url` that is not Amazon's. TENANT is 1 to 64 letters, digits and `_`, and not an access key's ID (20 capitals and digits). BUCKET is 3 to 63 lowercase letters, digits, `.` and `-`, with a letter or digit at each end, and not a port. A secret of that form cannot be told from a bucket.
A remote Filesystem (such as `hdfs://NAMESERVICE`) is identified by its URI.

One URI is one Filesystem. Adding a URI that is recorded import-only as a remote Filesystem, or the other way round, gives `STORAGE_CONFLICT` with the field `protocol`.

The URI of a remote or import-only Filesystem has one spelling, and Varve stores it, looks it up and answers it in that form.
Lowercase the scheme and host. Drop the scheme's own port: 80 for `http`, 443 for `https`, 21 for `ftp`, 8020 for `hdfs`.
Drop every `/` at the end, so an empty path and `/` are the same.
So `hdfs://analytics`, `HDFS://Analytics/` and `hdfs://analytics:8020` are one Filesystem, stored as the first.
Keep the rest of the path as it was given, with its letter case, percent-encoding, dots and repeated slashes. Only the source knows whether two such spellings name one folder.
A listing belongs to the Filesystem when the `source.uri` it records has the same form.

A Bucket is one identity of three parts: its protocol, the scope in which that protocol keeps names unique, and its name. All three tell one Bucket of the record from another, and Varve looks a request up by all three.

| Bucket protocol and options | Scope | Name |
|---|---|---|
| `s3` without `endpoint_url` | the AWS partition of `region`: `aws-cn` for a region that begins `cn-`, `aws-us-gov` for one that begins `us-gov-`, `aws` for any other | the bucket |
| `s3` with `endpoint_url` | the endpoint | the bucket |
| any other whose address has several parts, such as `azure_blob` | every part but the last, such as the storage account | the last part, such as the container |
| any other, such as `gcs` or `vercel_blob` | the whole protocol | the one part of the address |

Two endpoints are the same when they agree after normalization.
Lowercase the scheme and host. Drop the scheme's own port (443 for `https`, 80 for `http`).
Drop every `/` at the end of the path, however many there are.
Store `endpoint_url` in that form and look it up in that form. A stored value is already in that form.
An endpoint given back as it was answered names the same Bucket.
So `https://minio.example`, `https://MinIO.example:443/` and `https://minio.example//` are one endpoint, stored as the first.

Nothing else is part of the identity. Every other option, `path_style` included, can be changed, as can a region inside its partition and the region of a bucket at an endpoint ([`BucketOptions`](schemas/BucketOptions.md)).

Hold a listing made elsewhere to the identity as far as the listing records it.
Match an S3 listing made elsewhere that records no partition and no endpoint by protocol and name alone.
The inventory says so ([`commitInventory`, *A listing of an S3 bucket*](commitInventory.md#a-listing-of-an-s3-bucket)).

## A new storage

Without `slug`, a new Bucket takes the last part of its address (such as its bucket or container name), a new remote Filesystem takes the last part of its address (such as its HDFS nameservice), and a new import-only external Filesystem takes its URI host or last path segment, provided that is a valid slug nobody has; otherwise the request is refused with `SLUG_REQUIRED`.
A new local disk Filesystem has a slug only when `slug` gives one.
Only a request that adds a local disk Filesystem may send `slug: null`; a Bucket, remote Filesystem, or import-only external Filesystem request that sends `slug: null` is refused with `INVALID_REQUEST`.
Without a slug or with an explicit null, Varve adds a local disk Filesystem with a null `slug` and names it by its machine and path ([`Slug`](schemas/Slug.md)).

Varve refuses a supplied slug that a machine, a Filesystem or a Bucket already has with `SLUG_IN_USE`.
Varve writes `description` and `tags` on the new storage, by the rules of [Descriptions and tags](tags-and-descriptions.md). A member left out takes its default. New local disk Filesystems and Buckets default to `live_listing: true`; non-live-capable remote and import-only external Filesystems default to `live_listing: false`.

## A repeat is safe

A successful request for an already recorded storage adds none. It answers 200 with `created: false`.
The storage keeps its slug, options, pricing settings, description and tags, except for `marker_required` and `volume_id` of a Filesystem of the server's machine and `boot_volume_group` of any Filesystem (see [The marker](#the-marker)).

Varve validates the request before comparing it. On a repeat as on a new storage, it checks `cloud_account_id` first as [`Storage.cloud_account_id`](schemas/Storage.md#cloud_account_id) says.
Under that rule, one that names no cloud account is `CLOUD_ACCOUNT_NOT_FOUND` and one that breaks the rule is `INVALID_REQUEST`.
Only a cloud account that the Bucket could belong to is compared with the one recorded.

Varve compares what a repeat gives with what is recorded and never applies it. A difference gives `STORAGE_CONFLICT`.
The details name the storage and the first differing member (for example, `slug`, `options.region`, `tags.site`).
Compare members in this order: `protocol` of a remote or import-only Filesystem, `slug`, `description`, `live_listing`, `inventory_retention`, `cloud_account_id`, `anonymous`, `reader`, `options`, `pricing_settings`, `tags`.
Compare the members of `options` by name, and those of `pricing_settings` in schema order.
Compare the keys of `tags` in ascending byte order, so `tags.site` precedes `tags.team`.

- Skip an absent member, except that an absent `anonymous` is compared as false for S3 with `lookup_location: true`.
  Derive no slug and substitute no default for it. A repeat with no `slug`, or with no `path_style` whatever is recorded, is no conflict.
- Compare `slug`, `description`, `live_listing`, `inventory_retention`, `cloud_account_id`, `anonymous`, `reader`, and each member of `options` and `pricing_settings` for equality with the recorded value.
  An option of type `bool` that is not recorded is compared as false.
  Compare `endpoint_url` by the [endpoint rule](#which-storage-it-is).
- Compare `tags` key by key. Each key given must be recorded with that value. Skip a recorded tag the request does not name.
- `lookup_location`, `refresh` and the members of `filesystem` are instructions and are never a conflict.
  When the lookup reads a GCS location or an S3 region, compare those values as the request's own.

A Filesystem repeat carries out the folder and marker instructions after comparison and only when there is no conflict.
If the requested folder is not registered yet, Varve registers it and reports `registration_result.created: true`. This is how a caller adds a second folder of a recorded disk.
If `write_marker` requests a marker and the disk has none, Varve writes it subject to [The marker](#the-marker). After the write, the Filesystem requires it (`marker_required`).

A request refused with `STORAGE_CONFLICT` has registered nothing and written nothing, to the record or to the disk. Make changes with the [patch](updateStorage.md).

## A Filesystem

Without `filesystem.machine_id`, or with the ID of the machine running the server, a Filesystem is one mounted filesystem of that machine, recorded at the top of its mount.
`filesystem.path` may name any folder on it. The Filesystem is the mount that holds that folder, whether added by this call or recorded before.
Varve then registers the folder as [`registerPath`](registerPath.md) registers a path, with the first observation `refresh` allows.
The answer's `registration_result` shows where the folder is inside the Filesystem and what Varve did.

The top of the mount is the Filesystem's root, which needs no registration and is never read by this call.
With `mount_only`, Varve refuses a folder that is not the top of its mount with `NOT_A_MOUNT` instead.
The server reads the boot volume group of a Mac's boot disk and the marker itself, so `filesystem.boot_volume_group` and `filesystem.marker_id` are refused with `INVALID_REQUEST`.

The first Filesystem added also creates the record's own machine, under the default slug [`Record`](../../openapi/components/schemas/Record.yaml) shows.
When the host's name gives none, Varve refuses the request with `SLUG_REQUIRED` and names the machine.
When the Filesystem added holds Varve's record, the same call registers [Varve's own paths](wire-rules.md#varves-own-paths) in it.

A server that cannot look up the mounts of its machine cannot
know that a folder is the top of one, and adds no Filesystem
unchecked: the request is refused with `NOT_IMPLEMENTED`, whose
details have `mount_check_skipped: true`, and
nothing is added, registered or written.

## A Filesystem of another machine

With `filesystem.machine_id` naming another machine of the record ([`addMachine`](addMachine.md)), the request is about a Filesystem of that machine.
The server reads nothing of that machine: no folder, mount table or marker. It writes the record and nothing else.
The client on that machine checks the mount, reads the boot volume group of a Mac's boot disk and writes the marker, as [`storage add`](../cli/commands/storage-add.md#a-disk-of-another-machine) says.

Varve checks the request in this order:

1. A `filesystem.machine_id` that is not a machine ID is `INVALID_REQUEST`. One that no machine has is `MACHINE_NOT_FOUND`.
2. These members are refused with `INVALID_REQUEST`, which names the first of them given: `refresh`, whichever value it has; `filesystem.mount_only: false`; and `filesystem.write_marker: true`.
3. `filesystem.path` must be an absolute path as that machine spells it, in one of [the accepted forms](#the-path-on-another-machine). Any other is `INVALID_REQUEST`.
4. `filesystem.boot_volume_group`, when given, must be a group a Mac's boot disk can have, or it is `INVALID_REQUEST`.
   `filesystem.path` is then not a Windows path. Each `machine_path` is an absolute path in the form of a machine that is not Windows, and not `/`. Each `filesystem_path` is a path inside the Filesystem, and not its root.
   The firmlinks are in ascending order of `machine_path`, compared by components, with none twice, and there are at most 128. Where one firmlink's path lies inside another's, on the machine or in the Filesystem, both of its paths do, at the same place.
5. `filesystem.marker_id`, when given, is the ID in the marker the client read at the top of that mount. It must be a Filesystem ID, or it is `INVALID_REQUEST`.
   When it is not the Filesystem recorded at `filesystem.path`, or none is recorded there, the request is refused with `MARKER_CONFLICT`, as for [a marker the server reads](#the-marker-at-the-mount-top): `unknown_id`, `other_machine` or `recorded_elsewhere`.
6. The members of the storage are checked as for any Filesystem: a slug, `description`, `tags` and `inventory_retention`.

`filesystem.path` is the top of a mount on that machine.
The Filesystem is the one of that machine recorded with that `path`, two spellings of one path being the same; a request about it is a repeat, compared as [A repeat is safe](#a-repeat-is-safe) says.
Otherwise it is a new Filesystem of that machine. A new one has `marker_required: false`, a null `volume_id` and the `boot_volume_group` the client read, null when the request gives none.
`live_listing` takes its default, as on the server's machine. A live read of the Filesystem is refused with `ON_OTHER_MACHINE`, and it is read from an inventory alone ([`FilesystemSettings.machine_id`](../../openapi/components/schemas/FilesystemSettings.yaml)).

The root needs no registration, and nothing else is registered or observed. `registration_result` and `marker` are null.
Varve's own paths are never registered in such a Filesystem.

`filesystem.mount_only: true` states what holds and is taken. The ID of the server's own machine is the same as no `filesystem.machine_id`.

### The path on another machine

The record does not say what system a machine runs. How the path begins says how that machine spells paths, whatever machine the server runs on.

| The path begins with | The machine | Accepted form |
|---|---|---|
| One `/`, with no second `/` after it | Not Windows | `/`, or `/` and components joined by single `/`, as in `/mnt/work`. No `/` ends it. |
| A letter `A` to `Z` in either case, `:` and a separator | Windows, a drive | `X:\` alone, or `X:\` and components, as in `D:\data`. |
| `\\` or `//` | Windows, a network share | `\\SERVER\SHARE` alone, or followed by a separator and components, as in `\\nas\lab\data`. |

Any other beginning is refused, `D:` and `D:data` included.
The path is valid UTF-8 and holds no NUL. No component is empty, `.` or `..`.

On Windows these hold too:

- `\` and `/` are both separators, and single between components. One separator at the end is dropped.
- A component holds none of `:`, `*`, `?`, `"`, `<`, `>` and `|`, and no character below U+0020. It ends in no dot and no space.
- A component is no reserved device name. Those are `CON`, `PRN`, `AUX`, `NUL`, `CONIN$`, `CONOUT$`, and `COM` or `LPT` followed by one of `1` to `9`, `¹`, `²` or `³`. Case does not matter, and neither do spaces before the first dot or what follows it: `nul.txt` is refused.
- SERVER and SHARE are components, and hold no `#` and no `@` either. So the namespace forms `\\?\` and `\\.\` are refused.

Two Windows paths are one path when the drive letters, or the servers and the shares, are equal without regard to case, and every other component is equal as written.
Only the letters `A` to `Z` are compared without regard to case there. Every other character is compared as written.
So `d:/data` and `D:\data\` are one path, and `D:\Data` is another.

A path that begins with one `/` is never a Windows path. `/C:/x` is a folder named `C:` and what is in it, and it is not `C:\x`.
The record keeps the two apart, and a repeat with one never finds the other. The same holds for `/nas/lab` and `\\nas\lab`.

The paths of one machine's Filesystems are all Windows paths or all not.
The first Filesystem added says which. A new one whose path is of the other form is refused with `FILESYSTEM_CONFLICT` and the reason `other_path_form`.
A machine with no Filesystem takes either form. This rule is for another machine than the server's, whose system the server knows.

`filesystem.path` answers the spelling that machine uses, whatever system the server runs on:

| Path given | Answered |
|---|---|
| `/mnt/work` | `/mnt/work` |
| `c:/data/` | `C:\data` |
| `C:/` | `C:\` |
| `//NAS/Lab/data` | `\\NAS\Lab\data`, SERVER and SHARE in the case of the request that recorded it |

## Two Filesystems at one place

The firmlinks of a Mac's boot disk show its folders at paths outside its own, so two Filesystems recorded at different paths of a machine can be at one place.
Varve refuses a request that would record that with `FILESYSTEM_CONFLICT`. Its details have the reason `same_place` and name the other Filesystem in `storage_id`, and nothing is written, to the record or to the disk. It refuses:

- a boot volume group on a machine that has another Filesystem with one, or a Filesystem at `/`;
- a Filesystem at `/` of a machine that has a Filesystem with a boot volume group;
- a Filesystem, or a group, with which two Filesystems of the machine have one path once each `path` is written through the firmlinks.

This holds for the server's machine and for any other. A repeat for another machine that gives no group records no place, and is not checked.
A disk mounted at a folder of another Filesystem is at a place of its own, and is no conflict.

<a id="the-marker"></a>

## The marker at the mount top

A file `.varveio-fs` at the top of a mount holds one line, a Filesystem's ID. It only lets a disk be recognized.
Three operations look at it, each at the top of one mount and nowhere else.
This operation checks the mount it adds. [`updateStorage`](updateStorage.md#moving-a-filesystem) checks the place a Filesystem is moved to. [`writeStorageMarker`](writeStorageMarker.md) checks a Filesystem's recorded place.
A `.varveio-fs` anywhere else is an ordinary file.

Three rules hold for every Filesystem, on the server's machine and on another:

- Once Varve has written a Filesystem's marker or found it in place (`marker_required`), the marker is checked before every read of the disk, by the server or by the client that reads it. A disk without it is not read.
- Varve never writes a marker onto a volume other than the recorded one (`volume_id`). A Filesystem of another machine has no recorded volume, so `storage add` there writes none for one that requires its marker already.
- <a id="replace-a-disk"></a>A disk that replaces the recorded one is accepted on a person's word: mount it at the recorded path, write the Filesystem's ID alone on one line into the file `.varveio-fs` at its top, and add that path again. The add finds the marker, and on the server's machine records the new volume.

A marker that names the Filesystem the request is about is correct. For this operation that is the Filesystem recorded at this very mount.
For any other state that stops the write, Varve returns `MARKER_CONFLICT` and writes nothing to the record or to the disk.

| `reason` | What is at the top of the mount | Raised by | What a person does |
|---|---|---|---|
| `recorded_elsewhere` | a marker that names another Filesystem of the server's machine, recorded at another path | all three | The disk is that Filesystem. To have that disk here, first move or remove any Filesystem already recorded at this path, then move *the marked Filesystem*. For that move use `PATCH /storage/{storage}` with `filesystem.path`, which the command line spells `varve storage edit SLUG --path PATH`. |
| `other_machine` | a marker that names a Filesystem of another machine of this record | all three | Nothing here: the disk is that machine's |
| `unknown_id` | a marker that names an ID this record does not have: a cloned disk, or one that was in another record | all three | Removes the file by hand |
| `unreadable` | a `.varveio-fs` that cannot be used: it is a symbolic link, is not a regular file, does not hold one ID, or could not be opened | all three | Looks at the file |
| `missing` | no marker, where the Filesystem being moved requires its own | `updateStorage` | Mounts the right disk; or, when this is the disk and the file was deleted, puts the one line back by hand |
| `not_writable` | no marker, and the file could not be created: the mount is read-only, or the server may not write there | `writeStorageMarker`, and `write_marker` here | Makes the mount writable |

One case is not a refusal: when `write_marker` here meets `not_writable`, the Filesystem is added all the same and the failure is reported in `marker` of the answer.

The marker conflict details always include these four members:

| Member | Meaning |
|---|---|
| `reason` | The reason from the marker table |
| `marker_path` | Where the file is, or would be |
| `marker_id` | The ID the file holds, or null |
| `found_path` | The top of the mount looked at |

For `recorded_elsewhere` and `other_machine`, the details also identify the Filesystem the marker names.
They give its `storage_id`, `slug` (null for one that has none), `machine_id` and `recorded_path`.
For `missing`, they identify the Filesystem that requires the marker, with `storage_id` and `slug`.

Every `MARKER_CONFLICT` message prints `marker_path` and names no command. The server does not know the client's shell for quoting commands.
For `recorded_elsewhere` raised here, a client builds the step that moves the Filesystem from `storage_id` or `slug` and `found_path`, as the command line does.

On add, check the marker in this order:

1. A marker that is present and is not that of the Filesystem recorded at this mount gives `MARKER_CONFLICT`, whether or not a Filesystem is recorded there.
2. If the Filesystem recorded here requires its marker and the mount holds none, refuse with `STORAGE_UNREACHABLE` and the reason `marker_missing`. The mounted disk is not known to be the Filesystem's.
3. If `write_marker` is true, the mount holds no marker, and the volume there has an ID that is not the recorded `volume_id`, refuse with `INVALID_REQUEST` and the field `filesystem.write_marker`. It is another disk, and a marker would make it the Filesystem's. The message names both volumes and says how [a disk is replaced](#replace-a-disk).

Finding the recorded Filesystem's own marker in place makes that Filesystem require it from then on.
An answered request that finds that marker writes `marker_required:
true` in the record when it was false, whether or not `write_marker` was given.
A repeat records what it observes anew about the disk: the marker found, and the boot volume group (`boot_volume_group`), a fact of the machine read at each add.
With the Filesystem's own marker it also records the ID of the volume there as `volume_id`, when the volume has one. Without that marker `volume_id` stays as it was.
`updated_at` moves when any of these changes.
A marker that this operation writes counts as one found.
For a Filesystem of another machine the server observes none of them, and `volume_id` stays null. A repeat records what it gives, which the client read: the `filesystem.boot_volume_group`, and with its own marker as `filesystem.marker_id`, `marker_required: true`. Nothing makes that false again.
The server cannot check a client that sends a listing or a reading of such a Filesystem: the client checks the marker before it reads ([*Reading storage on the client or the server*](../cli/one-command-one-operation.md#reading-storage-on-the-client-or-the-server)).
A request that is refused, with whatever code, leaves `marker_required` as it was.

Varve never replaces and never removes a marker. It creates one only when asked, here with `write_marker` or later with `writeStorageMarker`, and only where there is none.
For a Filesystem of another machine, the server writes none. The command line on that machine writes it, with `varve storage add --machine --write-marker`, on the same terms ([`storage add`](../cli/commands/storage-add.md#a-disk-of-another-machine)).
