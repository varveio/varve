# Storage: rules

The parent object's `kind` and `protocol` select the shape of its
required `settings` object:

| `kind` | `protocol` | `settings` |
|---|---|---|
| `filesystem` | null | `FilesystemSettings` |
| `bucket` | a known protocol | that protocol's schema in `StorageSettings` |
| `bucket` | a protocol this server does not know | `{}` |

For a Bucket of an unknown protocol the server returns the stored
`protocol` and an empty `uri`, without exposing any opaque settings.
A Bucket of a known protocol with an unknown stored setting shows
only its known settings. This server reads neither from its
provider (`STORAGE_NOT_LISTABLE`) and changes neither
(`updateStorage`). Clients must accept other protocol strings
and ignore settings they do not understand. A newer server may
return populated settings for such a protocol.

`description` and `tags` are those of the storage's root path, the
same values the path `""` shows, so every path in the storage
inherits these tags.

## live_listing

With it off, a read that would be live fails with
`INVENTORY_REQUIRED` and never falls back to the inventory. A new
storage has it on. Existing storage keeps its stored setting.
Live Bucket listings require credentials unless anonymous and may incur request charges.
A read-only server reports the stored setting, as any server does, and reads nothing live, which its `features` say (`Server`, *A read-only server* in spec/api/schemas/Server.md).

**Live or the inventory.** What a storage holds is read from
one of two sources (`Source`): `live`, the storage itself,
or `inventory`, the inventory in use (`inventory_id`). Each
operation says which source it takes when the request names none:
`listEntries`, `getUsage`, `getLayouts`, `refreshPath`,
and `registerPath` for the first observation of a path.
However a supported source was chosen, it is checked by this one
rule, in this order, and a source that fails is never replaced by the other.
A read-only server refuses `live` that a request asks for with
`READ_ONLY` before any of these checks:

1. `inventory` needs an inventory in use. Without one the
   request is refused with `INVENTORY_REQUIRED` and the
   reason `no_inventory`.
2. `live`, on a Filesystem of a machine other than the
   server's, is refused with `ON_OTHER_MACHINE`.
3. `live`, with `live_listing` off, is refused with
   `INVENTORY_REQUIRED` and the reason `live_listing_off`,
   whether the request asked for `live` or the operation
   chose it.
4. `live`, on a storage that cannot be reached, is refused
   with `STORAGE_UNREACHABLE`.

The setting does not govern a listing that is asked for by
name, which is `createInventory`, `refreshMachine` and a
refresh of the root (`refreshPath`): a Bucket whose
`live_listing` is off is listed by them all the same. And
a refresh that names its listing reads that listing and
not the one in use, so none of the four checks is made
for it; `refreshPath` gives its own (*A listing named* in
spec/api/refreshPath-named-listing.md).

**The first observation of a path being registered**
(`registerPath`) is the one read that refuses nothing and
that chooses between the two sources itself. The
registration is committed first and stands whatever
follows; `RegistrationRefresh` says what happened, by the
first of these rows that holds:

| What holds | `outcome` | `source` | `error` |
|---|---|---|---|
| The request said `refresh: false`, or the path was registered already and the request did not itself say `refresh: true` | `skipped` | null | null |
| The path is the storage's root, the empty path, which always exists: it takes no observation, with `refresh: true` as without, because putting an inventory in use and an inventory count are the only ways a root gets an observation (`StoragePatch.inventory_id`, `buildFigures`), and what the request sets on the root is written all the same | `skipped` | null | null |
| The path is new, in a Bucket whose listing in use is of the whole Bucket, and the stored figures of the path or of a registered path above it count more than 1,000,000 files under it (`registerPath`): no read measures it, and the next inventory count does (`buildFigures`) | `skipped`, with `reason` `file_limit` | null | null |
| An inventory is in use, its listing has something at the path, and the path, being registered already, has an observation whose `observed_at` is later than that listing's end: the path keeps it, because an observation is never replaced by an older read (`refreshPath`, *What a read publishes* in spec/api/refreshPath-publication.md, rule 1), and no live read is made | `skipped` | null | null |
| An inventory is in use, and its listing has something at the path | `succeeded` | `inventory` | null |
| A live read is not allowed: check 2 or 3 above would refuse it, or the operation is `applyPathBatch` and the item does not say `refresh: true` | `skipped` | null | null |
| The live read was made and gave the path an observation, `absent` included | `succeeded` | `live` | null |
| The live read was tried and could not be made: the storage could not be reached, the provider refused, no credentials were found, or the lister does not read the storage (`refreshPath`, *What the lister does not read*) | `failed` | null | the refusal a live `refreshPath` would have answered: `STORAGE_UNREACHABLE` with its `reason`, or `STORAGE_NOT_LISTABLE` |
| The live read was made and gave the path no observation, because it kept the path as `not_reached`: its five seconds ended before it had found anything at the path, or it could not read the entry | `failed` | null | `INCOMPLETE_COVERAGE`, with `truncated_count` 0 and `not_reached_count` 1: the refusal that `refreshPath` with `require_full` answers for a path kept as `not_reached` |

So an inventory that does not list the path, which it may
not call `absent` because the path is registered after the
listing began, is passed over, and the live read is the
next source; so is an inventory whose listing cannot be
opened. A live read that is not allowed is no failure:
nothing was tried, and no source could serve the path. The
live read is the one a live `refreshPath` of the path
makes with `max_duration_seconds` 5, published for this
path alone, and its deadline is that member's: five
seconds after the read began, for all the read does. When
the five seconds stop it, the outcome follows what the
read had by then. Where it had found something at the
path, that is published as `truncated` and the outcome is
`succeeded`. Where it had found nothing, as when a
provider has not answered at all, there is no observation
to publish and none is made up: the path keeps the null it
was registered with, and the outcome is `failed`, by the
table's last row. `succeeded` always means that
`registration.observation` holds an observation this call
took. The registration stays committed in every row.

## inventory_retention

A new storage has `two`. An imported inventory (`ownership`
`external`) is never deleted by it, whatever the value, and
neither are its files. A change of the setting deletes
nothing when it is made: it is followed from the next such
listing that completes. `deleteInventory` and
`removeStorage` delete what they say whatever the value.

## inventory_id

Null when there is none. It is always a
`completed` inventory of this storage. It lists the whole
storage, or it is an imported listing of one prefix, which
those reads answer from at and under its `scope_prefix`
and not beside it (`importInventory`, *What is read while it is in use*
in spec/api/importInventory-reads.md). Three things change
it, and all three do what `StoragePatch.inventory_id`
describes: `updateStorage` with that member, a listing of
the whole storage made by Varve that completes
(`createInventory`), and `importInventory`. A change of it does not move
`updated_at`.


Each of those reads opens the listing where it is and
first checks that its manifest has the digest recorded in
`result.manifest_digest`. A listing that is gone, that
cannot be read, or whose manifest has another digest is not
read: the operation is refused with `INVENTORY_NOT_USABLE`
and the reason `unreadable`, and nothing is published. The
one exception is the first observation of a path being
registered, which passes such an inventory over
(`live_listing`). An answer from the figures
`buildFigures` stored for the inventory at its recorded
manifest, and an answer a read-only server kept, read no
listing and make no check (`importInventory`, *Reading it
afterwards* in spec/api/importInventory-record.md). The refusal changes nothing in the
record: the inventory stays in use throughout, until
another is put in its place or none is
(`StoragePatch.inventory_id`). Every read makes the check
anew, so the refusal repeats only while the check fails:
once the listing that was recorded is where it was again,
readable and with that manifest, the next read is answered
from it, and nothing has to be put in use again.

## cloud_account_id

One rule says what may be
stated, and `addStorage` and `updateStorage` both apply
it. The cloud account's provider has to match the Bucket: an
`aws` one for an `s3` Bucket that has no `endpoint_url`, a
`gcp` one for a `gcs` Bucket, an `azure` one for an
`azure_blob` Bucket. An `s3` Bucket at an `endpoint_url`
belongs to no cloud account, and neither does a Filesystem. A
value that breaks the rule is refused with `INVALID_REQUEST`
and the field `cloud_account_id`; an ID that names no cloud
account is `CLOUD_ACCOUNT_NOT_FOUND`. Both come before
`addStorage` compares a repeat, so a value that would be
refused for a new storage is never `STORAGE_CONFLICT`. A body
takes the ID, never a slug.

## anonymous

A Bucket with `anonymous: true` sends no provider credentials on live reads,
including retries. This applies to entries, usage, layouts, first observations,
refreshes and new inventory listings. A resumed inventory keeps the credential
mode it was started with.

For one live read, `listEntries`, `getUsage`, `getLayouts`, `refreshPath`
and `createInventory` accept `anonymous: true`. So do `registerPath`,
`updatePath` and `applyPathBatch` for first readings. These three registration operations refuse
`anonymous` for a Filesystem with `INVALID_REQUEST` before writing. Registration still uses
a suitable inventory first. Only batch items requesting a refresh can read
live. Setting the request member to false preserves the Bucket's own setting.
Authentication to the Varve server is independent of provider credentials.

A Bucket read without credentials has none to state: true
is refused with `INVALID_REQUEST` and the field `anonymous`
for a Filesystem, and for a Bucket that has an
`settings.profile` or a `cloud_account_id`, or would have one
once the request is applied. `addStorage` and
`updateStorage` both apply the rule, `addStorage` before
it compares a repeat. A shared access signature or an
account key in the server's environment is not a setting
of the Bucket and is not refused; it is not used for it.

## Related rules

- [A listing named](../refreshPath-named-listing.md#a-listing-named)
- [What the lister does not read](../refreshPath-buckets.md#what-the-lister-does-not-read)
- [What a read settles](../createInventory.md#what-a-read-settles)
- [One transaction settles it](../createInventory.md#one-transaction-settles-it)
- [What is read while it is in use](../importInventory-reads.md)
- [StoragePatch.inventory_id](StoragePatch.md#inventory_id)
