# Add a bucket

Put an S3 bucket, a Google Cloud Storage bucket, an Azure Blob container
or a Vercel Blob store in your record.

## Before you begin

Get the address and location of your bucket or container from the
provider. Choose a short name for it in your record. In the S3 example,
`archive` is the slug for `s3://example-archive`.

For a private bucket, give credentials that can list it to the machine
that reads it. Through `varve serve`, the server reads a bucket, with
the server's credentials, unless you add it with `--reader client`; the
machine that runs each command then reads it with its own. When
you run a command without a server, the command uses its own
environment. See [Readers](../concepts/storage.md#readers).

| Provider | Credentials for reads | Settings to get from the provider |
| --- | --- | --- |
| Amazon S3 | AWS credentials. Use `--s3-profile` to select a named AWS profile. A linked cloud account can supply a profile when the Bucket has none. | `--s3-region` is required. |
| Google Cloud Storage | Google Application Default Credentials. | Use `--gcs-location` and `--gcs-location-type`. If you chose the two regions for a dual-region bucket, give each with `--gcs-data-location`. |
| Azure Blob Storage | Varve tries `AZURE_STORAGE_SAS_TOKEN` first, then `AZURE_STORAGE_KEY`, then the Azure SDK's default Entra ID credentials. | Use `--azure-region`, `--azure-account-kind` and `--azure-redundancy`. |
| Vercel Blob | The store's token in `BLOB_READ_WRITE_TOKEN`. Use `--vercel-token-env` to name another variable. | None. |

To try the sample addresses, use a fresh [practice record](../concepts/record.md#example).
For a bucket at another S3 endpoint, see
[Add a bucket at an S3-compatible store](add-an-s3-compatible-bucket.md).

Replace the example names with your own. These policy examples have not been verified against real accounts.

### Amazon S3

Attach this IAM policy to the listing identity. It covers listing the bucket,
listing prefixes such as `archive:runs/` and the `HeadBucket` region lookup.
See [S3 listing permissions](https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListObjectsV2.html).

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": "s3:ListBucket",
      "Resource": "arn:aws:s3:::example-archive"
    }
  ]
}
```

**Optional for exact keys.** To let live `du` and `patterns` recognize an
existing object, add this statement to the policy's `Statement` array.
You can narrow the object ARN to the keys you need.
See [Troubleshoot an exact key lookup](troubleshooting.md#no-such-path-in-this-inventory).

```json
{
  "Effect": "Allow",
  "Action": "s3:GetObject",
  "Resource": "arn:aws:s3:::example-archive/*"
}
```

### Google Cloud Storage

Storage Object Viewer (`roles/storage.objectViewer`) includes `storage.objects.list`.
To grant only listing access, create a custom role in the bucket's project and bind it on the bucket.
For `--lookup-location`, change the permissions line below to `permissions=storage.objects.list,storage.buckets.get`.
See [Cloud Storage IAM roles](https://cloud.google.com/storage/docs/access-control/iam-roles).

```bash
project=example-project
bucket=example-archive
member="serviceAccount:varve-reader@$project.iam.gserviceaccount.com"
permissions=storage.objects.list
gcloud iam roles create varveBucketLister --project="$project" \
  --title="Varve bucket lister" --permissions="$permissions" --stage=GA
gcloud storage buckets add-iam-policy-binding "gs://$bucket" \
  --member="$member" --role="projects/$project/roles/varveBucketLister"
```

**Optional for exact keys.** For live `du` and `patterns`, use this permissions line when creating the role.
Varve needs `storage.objects.get` to look up the object.
After a `404 notFound`, it needs `storage.buckets.get` to confirm the bucket exists before reporting the key as absent.

```bash
permissions=storage.objects.list,storage.objects.get,storage.buckets.get
```

### Azure Blob Storage

For live `ls`, assign Storage Blob Data Reader on the container to the
Varve service principal. Use its **object ID**. See [List Blobs permissions](https://learn.microsoft.com/en-us/rest/api/storageservices/list-blobs#permissions).

```bash
subscription=YOUR_SUBSCRIPTION_ID
group=YOUR_RESOURCE_GROUP
principal=YOUR_SERVICE_PRINCIPAL_OBJECT_ID
account=examplemedia
container=example-archive
group_scope="/subscriptions/$subscription/resourceGroups/$group"
account_scope="$group_scope/providers/Microsoft.Storage/storageAccounts/$account"
az role assignment create --assignee-object-id "$principal" --assignee-principal-type ServicePrincipal \
  --role "Storage Blob Data Reader" --scope "$account_scope/blobServices/default/containers/$container"
```

Live `du`, live `patterns` and `inventory create` first call Get Account Information
to learn whether the namespace is flat or hierarchical. For these walks, create a role with that one
additional action and assign it on the storage account.

```bash
role=$(cat <<JSON
{
  "Name": "Varve Get Account Information",
  "Description": "Read the Blob service account information.",
  "Actions": ["Microsoft.Storage/storageAccounts/blobServices/getInfo/action"],
  "AssignableScopes": ["$group_scope"]
}
JSON
)
az role definition create --subscription "$subscription" --role-definition "$role"
az role assignment create --assignee-object-id "$principal" --assignee-principal-type ServicePrincipal \
  --role "Varve Get Account Information" --scope "$account_scope"
```

For SAS authorization, Varve reads one token from `AZURE_STORAGE_SAS_TOKEN`.
For walks, use an account SAS that also grants list permission (`l`).
If the account check is inconclusive, Varve can walk if Data Lake Filesystem Get Properties says which namespace the account has.
See [Get Account Information permissions](https://learn.microsoft.com/en-us/rest/api/storageservices/get-account-information#permissions) and [namespace troubleshooting](troubleshooting.md#varve-cannot-list-).

## 1. Record the bucket

Choose your provider below and give the address of the bucket or container.
These commands save the settings you supply.

For a public bucket that allows listing without credentials, add it with
`--anonymous`. For a single read before adding it, give `du`, `patterns` or `ls` its provider URI and `--anonymous`. The Bucket owner can incur LIST request charges.

For private S3 storage, give the bucket's region.

<!-- example: seed=empty -->
```console
$ varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
Added Bucket archive
…
Region:               eu-west-1
…
stderr> …
```

For Google Cloud Storage, give the location and its type together.

<!-- example: seed=empty -->
```console
$ varve storage add gs://example-archive --gcs-location us-central1 --gcs-location-type region --slug archive
Added Bucket archive
…
Location:             us-central1 (region)
…
stderr> …
```

For Vercel Blob, put the store's ID in the address. If a project has several
stores, name the variable that holds this one's token. It ends in
`_READ_WRITE_TOKEN`, and Varve saves its name, never the token.

<!-- example: seed=empty -->
```console
$ varve storage add vercel://store_a1B2c3D4 --vercel-token-env MEDIA_READ_WRITE_TOKEN --slug archive
Added Bucket archive
…
Token variable:       MEDIA_READ_WRITE_TOKEN
…
stderr> …
```

A Vercel Blob store has no reads without a token, so it takes no `--anonymous`,
and Varve estimates no cost for it.

For Azure, put the storage account and container in the address.

<!-- example: seed=empty -->
```console
$ varve storage add az://examplemedia/example-archive --azure-region eastus --azure-account-kind StorageV2 --azure-redundancy LRS --slug archive
Added Bucket archive
…
Region:               eastus
Account kind:         StorageV2
Redundancy:           LRS
…
stderr> …
```

## 2. Check the location

Check the location in your provider console.

- **S3** — Find the AWS Region in the bucket properties.
- **GCS** — Check the bucket location and location type.
- **Azure** — Check the storage account location. Varve uses the location you supply.
- **Vercel Blob** — Skip this step.

To save the location that S3 or GCS reports, add `--lookup-location` to the add command.
A server that serves other machines does not look up the location of a
bucket added with `--reader client`, or recorded with it before; give the
location yourself.
For example, run `varve storage add s3://example-archive --s3-region eu-west-1 --slug archive --lookup-location`.
If the lookup is skipped, Varve keeps the location you supplied.

S3 and GCS lookups honor `--anonymous`. A public GCS lookup needs access to the bucket metadata.
For a recorded S3 region, see [Troubleshoot an S3 redirect](troubleshooting.md#the-bucket-is-in-another-region).

## Check it worked

Check the saved address for your provider. Here is the Azure example.

<!-- example: continue -->
```console
$ varve storage show archive
Address:              archive:
…
URI:                  az://examplemedia/example-archive
…
```

Match the saved address to your bucket. `storage show` reads only the record.
Your first listing uses your credentials for a private bucket.

## Next

- [List a whole storage](list-a-storage.md)
- [Add a disk](add-a-disk.md)
- [Record a cloud account](record-a-cloud-account.md)
