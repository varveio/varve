# Storage errors

The conflicting field, the stored settings or the cause of a failed read determines the message and the next step.

## The storage conflict sentence

FIELD names the flag setting `details.field` for the requested kind and protocol, for example `--slug`, `--s3-region` or `--tag site`.

| Condition | Sentence |
|---|---|
| `--lookup-location` and a field the lookup can set | `SLUG is recorded already, and its FIELD is not the one this add would record` |
| `storage edit` and field `filesystem.path` | `SLUG is recorded at that path` |
| Otherwise | Use the ordinary sentence in the [error entry](../../cli/errors/STORAGE_CONFLICT.yaml). |

## The single field edit step

For `storage add`, first apply the [lookup comparison step](#the-lookup-comparison-step).
Otherwise, when `storage edit` has a flag for the conflicting field and that field is outside the requested protocol’s groups, use this step.

| Requested storage | Editable fields outside the groups |
|---|---|
| Applicable kinds and protocols | `slug`, `description`, a key of `tags`, `live_listing`, `inventory_retention`, `cloud_account_id`, `anonymous` |
| Any Bucket also | Any member of `options` but `endpoint_url` |

Begin with `to change it: varve storage edit SLUG `. Append the long flag and the value typed to `storage add`, so the command runs as printed. Example: `to change it: varve storage edit work --slug second`.

| Typed flag | What the step uses |
|---|---|
| Short name | Long name, for example `--description` for `-d`. |
| `--tag` | Only the pair for the conflicting key, for example `--tag site=lab-3`. |
| A flag with a `--no-` form, such as `--live-listing` or `--s3-path-style` | The one typed. |
| S3 lookup conflict on an omitted `--anonymous` | Omit the step. |

## The grouped edit step

When `storage add` reports a field in the requested protocol’s group, the lookup comparison and the [two GCS exceptions](#changing-a-recorded-dual-region) take precedence.
Otherwise use the same edit step with every flag of that group typed to `storage add`, whichever group member conflicted.
Keep each value as typed.

| Requested protocol and conflicting fields | Flag order |
|---|---|
| GCS: `pricing_settings.location`, `pricing_settings.location_type`, `pricing_settings.data_locations` | `--gcs-location`, `--gcs-location-type`, then every `--gcs-data-location` in typed order. |
| Azure: `pricing_settings.region`, `pricing_settings.account_kind`, `pricing_settings.redundancy` | `--azure-region`, `--azure-account-kind`, `--azure-redundancy`. |

Examples: `to change it: varve storage edit results --gcs-location us --gcs-location-type multi-region` and `to change it: varve storage edit media --azure-region eastus --azure-account-kind StorageV2 --azure-redundancy LRS`.
A location alone fails when its type is missing. A region alone fails when its kind and redundancy are missing.
The group that `storage add` accepted together supplies a runnable step, subject to the two GCS exceptions.

## Changing a recorded dual region

After `STORAGE_CONFLICT`, `storage add` calls `getStorage` by `details.storage_id` only when all these conditions hold.

- The requested protocol is GCS and the field belongs to the GCS location group.
- The caller explicitly typed a `--gcs-location-type` other than `dual-region`.
- The add did not send `--lookup-location`.

For this `storage add` conflict, the typed `--gcs-location-type` is not `dual-region`. Choose the step by the read result.

| Result of the read | Step |
|---|---|
| The Bucket has two recorded data locations (`pricing_settings.data_locations` is given) | `SLUG is recorded with two data locations, which only a dual-region has: forget its location first (--remove-gcs-location), then state the new one`. Omit the `varve storage edit` command. |
| The read does not answer with the Bucket | `SLUG could not be read again: if it is recorded with two data locations, forget its location first (--remove-gcs-location), then state the new one`. Give no `varve storage edit` command: the CLI cannot determine whether it would run. |
| The Bucket has no recorded data locations | Use the [grouped edit step](#the-grouped-edit-step). |

[`PricingSettings`](../../openapi/components/schemas/PricingSettings.yaml) permits `data_locations` only for a `dual-region`. No flag removes just the two data locations.

## The unlistable storage message

| Failure | What the message identifies |
|---|---|
| `ls` cannot list an Azure level | Give both indistinguishable causes: Azure returned the level out of order, or the level contained a directory-marked blob and the account’s namespace could not be determined. |
| `refresh` cannot list an Azure container | The account does not say whether its namespace is flat or hierarchical. |
| Either command on an S3 directory bucket | The Bucket is a directory bucket and Varve does not read it live. |
| This version does not know the Bucket’s provider or a stored setting | Name the provider instead of the storage. Say this Varve does not know the provider or every Bucket setting and to use the Varve that added it. |

For plain `ls`, or live `du` or `patterns` on a Bucket, print `to use a listing made elsewhere: varve inventory import --help`.

See the [live listing refusals](../api/refreshPath-buckets.md#what-the-lister-does-not-read).
Inside a registration receipt (`refresh.error`), `register` prints the message in its warning with no step.

## The unreachable storage sentence

| Reason | Wording |
|---|---|
| No mount at the path | `nothing is mounted at its path` |
| Missing disk marker | `its disk has no marker` |
| Different Filesystem marker | `its disk has another Filesystem's marker` |
| Unreadable marker | `its marker cannot be read` |
| Bucket missing at the provider | `the provider has no such bucket` |
| `access_denied` on a signed Bucket read or location lookup | `access was denied or credentials were unavailable. Check the bucket policy and the credentials available to the Varve server (or the command when no server is used).` |
| `access_denied` on an anonymous Bucket read or location lookup | `anonymous listing was denied, so check that this bucket allows public listing.` |
| Other `access_denied`, including when the storage cannot be read | `access was denied` |
| `region_redirect` | `the bucket is in another region`. Append ` (REGION)` when the provider reported a region. |
| Provider unreachable | `the provider could not be reached` |

For a missing marker, the step to mount the right disk comes first. The next is `to use another disk in its place: write the line ID alone into the file .varveio-fs at its top, then run varve storage add PATH`, ID the Filesystem's.
Varve reads a Filesystem that requires its marker only where it finds it, and never writes that marker onto a volume other than the recorded one. So the person who replaces the disk writes it, and the add then takes the disk as the Filesystem's ([*Replace a disk*](../api/addStorage.md#replace-a-disk)).
For a marker that cannot be read, print `if it is its disk: make .varveio-fs at the top of PATH a plain file that holds the line ID alone, then run the command again`.

For `region_redirect`, print `to fix the region: varve storage edit SLUG --s3-region REGION` when `details.region` is present.
Otherwise print `to check the region: repeat storage add with --lookup-location`.

For a Bucket of any protocol, use the Bucket's `access_denied` wording for both explicit and implicit live reads.
This includes `ls`, `du` and `patterns` with `--live` or with no inventory in use. Print no separate step.
A read is anonymous when the Bucket setting or `--anonymous` requests it.

For `access_denied` from `storage add --lookup-location`, use the returned Bucket ID for SLUG.
S3 and GCS location lookups follow the request's `--anonymous` flag.

For an unrecorded Bucket, print the URI operation’s message. Failed S3 region discovery (`region_redirect`) prints `S3 region discovery failed for URI` and the step `to name its region: repeat the command with --s3-region REGION`.

For `host_not_found`, substitute `details.host` for HOST. Use `the host HOST was not found; ` followed by the explanation in this table.

| Storage whose host was not found | Ending |
|---|---|
| S3 without an endpoint | `its region or endpoint is likely wrong`. Example: `archive cannot be reached: the host archive.s3.us-east1.amazonaws.com was not found; its region or endpoint is likely wrong`. |
| S3 with an endpoint | `its endpoint is likely wrong` |
| Azure container | `its storage account name is likely wrong` |
| Any other Bucket | End at `was not found`, with no `; `. |

## Steps for an unknown host

| Storage with reason `host_not_found` | Step |
|---|---|
| S3 Bucket without an endpoint | `to change its region: varve storage edit SLUG --s3-region REGION`. Example: `to change its region: varve storage edit archive --s3-region REGION`. |
| S3 Bucket with an endpoint | `to use another endpoint: add the Bucket again with --endpoint-url`. Give the explanation without a command. The endpoint is fixed at add time and `storage edit` has no flag for it. |
| Any other Bucket | No step. |

## The cloud account conflict sentence

For `cloud-account edit`, print `the cloud account SLUG has that account ID`.
Otherwise print `the cloud account SLUG is recorded already, and its FIELD is not the one given`.
When `details.cloud_account_id` is null, whether `details.field` is null or not, print the server's message as it is.

## The machine conflict sentence

Print `the machine SLUG is recorded already, and its FIELD is not the one given`.
Take SLUG from the request and FIELD from the details' `field`.

## The disk move step

For `storage add` with reason `recorded_elsewhere`, print the step when the details have a `slug`.
Print none for the refusal that `storage add --machine` makes for another machine: `storage edit` does not move a Filesystem of another machine.
Use `if this is that disk, move it: varve storage edit SLUG --path PATH`. Take SLUG from the details’ `slug` and PATH from their `found_path`.
[Quote the command words](errors.md#format-command-steps-and-command-line-mistakes) for this system.
For example, print `varve storage edit archive --path '/mnt/my disk'`. On Windows quote that path as `"/mnt/my disk"`.

## The required slug sentence

RESOURCE is `machine`, `Bucket`, `Filesystem` or `cloud account`. A local disk Filesystem needs no slug.
When `candidate` is null, print `this RESOURCE needs a slug`.
Otherwise begin with `"CANDIDATE" cannot be the slug of this RESOURCE: `.
Append the reason in words: `it is not a valid slug`, `it is reserved` or `it is in use`.

## The suggested slug step

1. Lowercase the candidate and replace each run of characters that a slug cannot contain with `-`.
2. Suggest the result if it is valid and differs from the candidate. Otherwise suggest the word `SLUG`.
3. For a machine, print `to name the machine: varve machine edit --slug `. Otherwise print `to give it one: --slug `. Append the suggestion.

## The lookup comparison step

For `storage add --lookup-location`, apply this step to an S3 region or a GCS location, location type or data locations.
Print `to compare: varve storage show SLUG` in place of the following steps, whether the lookup succeeded or was skipped.

## The storage contents sentence

Begin with `SLUG has `. Include the following counts in order, joined by ` and ` when both apply.

| Count | Words |
|---|---|
| `path_count` above zero | `N registered path(s)` |
| `inventory_count` above zero | `1 inventory` or `N inventories` |

## The unlistable storage step

For `ls --live`, print `to read it from its inventory: leave out --live`.
A `refresh` gives no step. Listing such a container or bucket fails as the read did (`createInventory`).
