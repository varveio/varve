# addStorage: rules

An add request identifies a Filesystem or Bucket. It can add a storage or match one already in the record.

## What it touches

Adding a Bucket writes the record and nothing else. By default, Varve contacts no provider and reads nothing.
With `lookup_location: true`, Varve reads GCS metadata or the S3 region ([`CreateStorageRequest.lookup_location`](schemas/CreateStorageRequest.md#lookup_location)).
For Azure Blob with lookup requested, Varve makes no lookup, keeps the stated settings and reports `location_lookup_skipped: true`.

Adding a Filesystem reads the mount table and the marker at the top of the mount.
Varve inspects the folder and takes its first observation as [`registerPath`](registerPath.md) describes.
It lists nothing else, and it writes to the disk only when `write_marker` asks for the marker.

## Which storage it is

Varve settles which storage it is before choosing a slug or applying a default.
For a Filesystem, find the mount of the server's machine that holds `settings.path`. See [*Placing a machine's path* in `FilesystemSettings`](schemas/FilesystemSettings.md).
The Filesystem is already recorded when one on that machine has the mount's top as its `path`.

A Bucket is one identity of three parts: its protocol, the scope in which that protocol keeps names unique, and its name. All three tell one Bucket of the record from another, and Varve looks a request up by all three.

| Bucket protocol and settings | Scope | Name |
|---|---|---|
| `s3` without `endpoint_url` | the AWS partition of `region`: `aws-cn` for a region that begins `cn-`, `aws-us-gov` for one that begins `us-gov-`, `aws` for any other | `bucket` |
| `s3` with `endpoint_url` | the endpoint | `bucket` |
| `gcs` | all of Google Cloud Storage | `bucket` |
| `azure_blob` | `storage_account` | `container` |

Two endpoints are the same when they agree after normalization.
Lowercase the scheme and host. Drop the scheme's own port (443 for `https`, 80 for `http`).
Drop every `/` at the end of the path, however many there are.
Store `endpoint_url` in that form and look it up in that form. A stored value is already in that form.
An endpoint given back as it was answered names the same Bucket.
So `https://minio.example`, `https://MinIO.example:443/` and `https://minio.example//` are one endpoint, stored as the first.

Nothing else is part of the identity: `path_style`, a region inside its partition, and the region of a bucket at an endpoint are settings.

Hold a listing made elsewhere to the identity as far as the listing records it.
Match an S3 listing made elsewhere that records no partition and no endpoint by protocol and name alone.
The inventory says so ([`importInventory`, *A listing of an S3 bucket*](importInventory-checks.md#a-listing-of-an-s3-bucket)).

## A new storage

Without `slug` a new Bucket takes its bucket or container name, provided that is a valid slug nobody has; otherwise the request is refused with `SLUG_REQUIRED`.
A new Filesystem has a slug only when `slug` gives one.
A request that adds a Filesystem may send `slug: null`; one that adds a Bucket may not.
Without a slug or with an explicit null, Varve adds the Filesystem with a null `slug` and names it by its machine and path ([`Slug`](schemas/Slug.md)).

Varve refuses a supplied slug that a machine, a Filesystem or a Bucket already has with `SLUG_IN_USE`.
Varve writes `description` and `tags` on the new storage. A member left out takes its default. New storage defaults to `live_listing: true`.

## A repeat is safe

A successful request for an already recorded storage adds none. It answers 200 with `created: false`.
The storage keeps its slug, settings, description and tags, except for `marker_required` when its marker is found in place (see [The marker](#the-marker)).

Varve validates the request before comparing it. On a repeat as on a new storage, it checks `cloud_account_id` first as [`Storage.cloud_account_id`](schemas/Storage.md#cloud_account_id) says.
Under that rule, one that names no cloud account is `CLOUD_ACCOUNT_NOT_FOUND` and one that breaks the rule is `INVALID_REQUEST`.
Only a cloud account that the Bucket could belong to is compared with the one recorded.

Varve compares what a repeat gives with what is recorded and never applies it. A difference gives `STORAGE_CONFLICT`.
The details name the storage and the first differing member (for example, `slug`, `settings.region`, `tags.site`).
Compare members in the order of the list below. Within an object follow schema order.
Compare the keys of `tags` in ascending byte order, so `tags.site` precedes `tags.team`.

- Skip an absent member, except that an absent `anonymous` is compared as false for S3 with `lookup_location: true`.
  Derive no slug and substitute no default for it. A repeat with no `slug` or with no `path_style` for a Bucket recorded with `path_style: true` is no conflict.
- Compare `slug`, `description`, `live_listing`, `inventory_retention`, `cloud_account_id`, `anonymous`, and each member of the Bucket's `settings` object for equality with the recorded value.
  Compare `endpoint_url` by the [endpoint rule](#which-storage-it-is).
- Compare `tags` key by key. Each key given must be recorded with that value. Skip a recorded tag the request does not name.
- `lookup_location`, `refresh` and the members of a Filesystem's `settings` are instructions and are never a conflict.
  When the lookup reads GCS settings or an S3 region, compare those values as the request's settings.

A Filesystem repeat carries out the folder and marker instructions after comparison and only when there is no conflict.
If the requested folder is not registered yet, Varve registers it and reports `registration_result.created: true`. This is how a caller adds a second folder of a recorded disk.
If `write_marker` requests a marker and the disk has none, Varve writes it subject to [The marker](#the-marker). After the write, the Filesystem requires it (`marker_required`).

A request refused with `STORAGE_CONFLICT` has registered nothing and written nothing, to the record or to the disk. Make changes with the [patch](updateStorage.md).

## A Filesystem

A Filesystem is one mounted filesystem of the machine running the server, recorded at the top of its mount.
`settings.path` may name any folder on it. The Filesystem is the mount that holds that folder, whether added by this call or recorded before.
Varve then registers the folder as [`registerPath`](registerPath.md) registers a path, with the first observation `refresh` allows.
The answer's `registration_result` shows where the folder is inside the Filesystem and what Varve did.

The top of the mount is the Filesystem's root, which needs no registration and is never read by this call.
With `mount_only`, Varve refuses a folder that is not the top of its mount with `NOT_A_MOUNT` instead.

The first Filesystem added also creates the record's own machine, under the default slug [`Record`](../../openapi/components/schemas/Record.yaml) shows.
When the host's name gives none, Varve refuses the request with `SLUG_REQUIRED` and names the machine.
When the Filesystem added holds Varve's record, the same call registers [Varve's own paths](wire-rules.md#varves-own-paths) in it.

A server that cannot look up the mounts of its machine cannot
know that a folder is the top of one, and adds no Filesystem
unchecked: the request is refused with `NOT_IMPLEMENTED`, whose
details have `mount_check_skipped: true` (experimental), and
nothing is added, registered or written.

<a id="the-marker"></a>

## The marker at the mount top

A file `.varveio-fs` at the top of a mount holds one line, a Filesystem's ID. It only lets a disk be recognised.
Three operations look at it, each at the top of one mount and nowhere else.
This operation checks the mount it adds. [`updateStorage`](updateStorage.md#moving-a-filesystem) checks the place a Filesystem is moved to. [`writeStorageMarker`](writeStorageMarker.md) checks a Filesystem's recorded place.
A `.varveio-fs` anywhere else is an ordinary file.

A marker that names the Filesystem the request is about is correct. For this operation that is the Filesystem recorded at this very mount.
For any other state that stops the write, Varve returns `MARKER_CONFLICT` and writes nothing to the record or to the disk.

| `reason` | What is at the top of the mount | Raised by | What a person does |
|---|---|---|---|
| `recorded_elsewhere` | a marker that names another Filesystem of the server's machine, recorded at another path | all three | The disk is that Filesystem. To have that disk here, first move or remove any Filesystem already recorded at this path, then move *the marked Filesystem*. For that move use `PATCH /storage/{storage}` with `kind: filesystem` and `settings.path`, which the command line spells `varve storage edit SLUG --path PATH`. |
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

Finding the recorded Filesystem's own marker in place makes that Filesystem require it from then on.
An answered request that finds that marker writes `marker_required:
true` in the record when it was false, whether or not `write_marker` was given.
That is the one thing a repeat changes in a storage, moving its `updated_at`.
A request that is refused, with whatever code, leaves `marker_required` as it was.

Varve never replaces and never removes a marker. It creates one only when asked, here with `write_marker` or later with `writeStorageMarker`, and only where there is none.
