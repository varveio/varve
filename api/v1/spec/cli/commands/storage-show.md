# varve storage show: rules

- A Bucket whose `options.endpoint_url` has the scheme `http` and whose `anonymous` is false, read with credentials, gets, after its lines, the note `storage add` prints for it, in the same words and with the same step (`storage add`): `note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network`, then `  endpoint: ENDPOINT`. With `-o json` it is not printed. A Bucket whose `anonymous` is true is read without credentials and gets no note, from `storage show` or `storage add`

## The Cost estimate line

Choose the words from `pricing.service` in the storage's `pricing` ([`Storage`](../../../openapi/components/schemas/Storage.yaml), [`StoragePricing`](../../../openapi/components/schemas/StoragePricing.yaml)). Do not read the endpoint to choose them.
Use the [one-Bucket price-list note](../output-cost.md#mark-an-assumed-price) after the label, without `estimated`.

| Storage pricing | Value after the label |
|---|---|
| The `service` is `cloudflare-r2` | `at Cloudflare R2 list prices` |
| The service is `backblaze-b2` | `at Backblaze B2 pay-as-you-go list prices` |
| The `price_basis` is `assumed` and the service is `tigris` | `at Tigris Global / Single-Region list prices (placement assumed); this Bucket's actual placement may cost more` |
| The service is `aws-s3` and the `price_basis` is `assumed` (unrecognized endpoint) | `at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ` |
| The `price_basis` is `assumed` and the service is `azure-blob` | `at Azure list prices for a flat namespace; this account's namespace is not known` |
| Any other storage | Omit the line. This includes a Filesystem, a Bucket with null `pricing`, and Amazon S3, GCS or Azure list prices for the recorded location. |

The receipt of [`storage add`](storage-add.md) uses the same `pricing` and the same rule. The `cloudflare-r2` and `backblaze-b2` services use their [own provider lists](../output-cost.md#name-the-provider-list-for-cloudflare-r2-or-backblaze-b2).

## The Address line

Use [the root address `slug:` or the slugless Filesystem form `machine:/path`](../targets-display.md#print-a-path-in-text).

## The Slug line

Show `slug` under [the rule for a null line](../output-human.md#text-for-people).

## The Machine line

Print the slug of `filesystem.machine_id`. Append ` (this machine)` when it identifies the record's own machine, given by `own_machine` in `getRecord`; through a server, append ` (the server's machine)`.

## The Volume ID line

For a Filesystem with a known volume ID, print `filesystem.volume_id.kind`, a space and `filesystem.volume_id.value`.

## The Inventory line

Show `inventory_id`. When it is null, print `none`.

## The Inventory location line

Use `inventory_use.location` for the listing's location.
Print this line and the following four inventory details only when `inventory_use` is not null.
For each of the five lines, omit it when its own member is null or absent.

## The Volume space line

Use the disk holding the Filesystem root as measured by the inventory in use, never its current space.
Print `inventory_use.space.available_bytes` as a size, ` available of ` and `inventory_use.space.total_bytes` as a size (`Space`).
For example, `Volume space:  1.0 KiB available of 4.0 KiB`.
Omit the line when `inventory_use` has no `space`. A Bucket's inventory never has it.

## The Cloud account line

Print the slug of `cloud_account_id`. For a Bucket without one, print `none`.

## The option lines

Print one line for each member of `options`, in name order.
Label it with the option's `label` in [`ProtocolOption`](../../../openapi/components/schemas/ProtocolOption.yaml), such as `Region`, `Endpoint URL` or `Path-style addressing`. Label an option this Varve does not know with its name.
Print `yes` or `no` for an option of type `bool`, and the value as it is for any other.
Redact credentials, a query and a fragment in an option of class `endpoint`, such as `endpoint_url`.

## The Location line

Print `pricing_settings.location`, then `pricing_settings.location_type` in brackets, then `pricing_settings.data_locations` joined by ` + `.
