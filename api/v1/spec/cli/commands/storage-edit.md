# varve storage edit: rules

- Every flag is sent as its `sends` says. Flags that set `settings` supply the
  selectors: --path sends `kind: filesystem` with no protocol, and a Bucket
  settings flag sends `kind: bucket` with the flag's protocol. Settings flags
  selecting different kinds or protocols fail with `INVALID_REQUEST`, exit 1,
  and send no patch. An edit without settings flags omits both selectors. The
  operation refuses selectors that do not match the target (`INVALID_REQUEST`,
  exit 1). With --s3-region the command reads the storage first (`getStorage`),
  and for an S3 Bucket that has no endpoint a --s3-region not shaped like an AWS
  region is a mistake of the command line, exit 2, and nothing is written ([*The
  command line's own mistakes*](../errors.md)).

- --anonymous is refused by the operation (`INVALID_REQUEST`, field `anonymous`, exit 1) for a Bucket that keeps a profile or a cloud account after the edit ([`Storage.anonymous`](../../api/schemas/Storage.md#anonymous)); --remove-s3-profile and --remove-cloud-account, typed with it, take them away in the same edit.

- Without --all-containers an edit changes the one storage it names. With it,
  the operation also writes the three settings of an Azure container's price
  (`settings.region`, `settings.account_kind` and `settings.redundancy`), as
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

## Removing the S3 profile

Send null for settings.profile.

## Removing the GCS location

Send null for settings.location, settings.location_type and settings.data_locations.

## Removing Azure pricing

Send null for settings.region, settings.account_kind and settings.redundancy.

## The Updated line

Print `Updated STORAGE`. For STORAGE use the slug after the edit, or for a Filesystem without one, [the address of its root](../targets-display.md#print-an-entity-name).
