# varve storage edit: rules

- Every flag is sent as its `sends` says: --path in `filesystem`, an option's
  flag in `options` and a pricing flag in `pricing_settings`. Flags of two
  protocols, or --path with a flag of a protocol, fail with
  `INVALID_REQUEST`, exit 1, and send no patch. The operation refuses a member
  that the target does not take (`INVALID_REQUEST`, exit 1).
  With --s3-region the command reads the storage first (`getStorage`),
  and for an S3 Bucket that has no endpoint a --s3-region not shaped like an AWS
  region is a mistake of the command line, exit 2, and nothing is written ([*The
  command line's own mistakes*](../errors.md)).

- The --remove- form of an option's flag sends null for the option, so that its
  default applies again. --endpoint-url has no form here: an endpoint never
  changes ([`BucketOptions`](../../api/schemas/BucketOptions.md#what-can-change)).

- --anonymous is refused by the operation (`INVALID_REQUEST`, field `anonymous`, exit 1) for a Bucket that keeps a profile or a cloud account after the edit ([`Storage.anonymous`](../../api/schemas/Storage.md#anonymous)); --remove-s3-profile and --remove-cloud-account, typed with it, take them away in the same edit.

- Without --all-containers an edit changes the one storage it names. With it,
  the operation also writes the three settings of an Azure container's price
  (`region`, `account_kind` and `redundancy` of `pricing_settings`), as
  STORAGE holds them after the edit, on every other container of its storage
  account, in the same call and all or none (`updateStorage`, [*Every container
  of a storage account*](../../api/updateStorage.md)); what every other flag
  sets is STORAGE's alone. --all-containers with no other flag gives the others
  what STORAGE holds already. For a storage that is no Azure container the
  operation refuses it (`INVALID_REQUEST`, field `all_containers`, exit 1).

## Stopping inventory use

Send null for inventory_id.

## Unlinking a cloud account

Send null for cloud_account_id.

## Removing the GCS location

Send null for `location`, `location_type` and `data_locations` of `pricing_settings`.

## Removing Azure pricing

Send null for `region`, `account_kind` and `redundancy` of `pricing_settings`.

## The Updated line

Print `Updated STORAGE`. For STORAGE use the slug after the edit, or for a Filesystem without one, [the address of its root](../targets-display.md#print-an-entity-name).
