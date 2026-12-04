# Add a bucket

Put an S3 bucket, a Google Cloud Storage bucket or an Azure Blob container
in your record.

## Before you begin

Get the address and location of your bucket or container from the
provider. Choose a short name for it in your record. In the S3 example,
`archive` is the slug for `s3://example-archive`.

For a private bucket, give the Varve server process credentials that can list it.
When you run a command without a server, the command uses its own environment.

| Provider | Credentials for reads | Settings to get from the provider |
| --- | --- | --- |
| Amazon S3 | AWS credentials. Use `--s3-profile` to select a named AWS profile. A linked cloud account can supply a profile when the Bucket has none. | `--s3-region` is required. |
| Google Cloud Storage | Google Application Default Credentials. | Use `--gcs-location` and `--gcs-location-type`. If you chose the two regions for a dual-region bucket, give each with `--gcs-data-location`. |
| Azure Blob Storage | Varve tries `AZURE_STORAGE_SAS_TOKEN` first, then `AZURE_STORAGE_KEY`, then the Azure SDK's default Entra ID credentials. | Use `--azure-region`, `--azure-account-kind` and `--azure-redundancy`. |

Grant the listing identity the permissions for your bucket or container.

- **S3** — Grant `s3:ListBucket` on the bucket ARN (for example, `arn:aws:s3:::example-archive`). The same action covers the `HeadBucket` region lookup. For a key without a trailing slash, Varve calls `HeadObject`. Grant `s3:GetObject` on `arn:aws:s3:::example-archive/*` for that check. A prefix ending in `/` needs only `s3:ListBucket`. [S3 listing permissions](https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListObjectsV2.html).
- **GCS** — Grant `storage.objects.list`, included in Storage Object Viewer (`roles/storage.objectViewer`). Location lookup also needs `storage.buckets.get`. [Cloud Storage IAM roles](https://cloud.google.com/storage/docs/access-control/iam-roles).
- **Azure** — For the List Blobs call in live `ls`, use the **Storage Blob Data Reader** role on the container, or a SAS with list permission (`l`). [List Blobs permissions](https://learn.microsoft.com/en-us/rest/api/storageservices/list-blobs#permissions).

On Azure, live `du`, live `summary` and `inventory create` first call Get Account Information to confirm the namespace is flat.
With Entra ID, grant `Microsoft.Storage/storageAccounts/blobServices/getInfo/action` in addition to Storage Blob Data Reader, which lacks that action.
For SAS authorization, this call needs an account SAS.

If Get Account Information cannot tell, Varve can try Data Lake Filesystem Get Properties.
The walk can proceed if that fallback establishes a flat namespace.
See [Get Account Information permissions](https://learn.microsoft.com/en-us/rest/api/storageservices/get-account-information#permissions) and [namespace troubleshooting](troubleshooting.md#varve-cannot-list-).

To try the sample addresses, use a fresh [practice record](../concepts/record.md#example).
For a bucket at another S3 endpoint, see
[Add a bucket at an S3-compatible store](add-an-s3-compatible-bucket.md).

## 1. Record the bucket

Choose your provider below and give the address of the bucket or container.
These commands save the settings you supply.

For a public bucket that allows listing without credentials, add it with
`--anonymous`.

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

In the provider console, look for the AWS Region in the S3 bucket's properties, the GCS bucket's location and location type, or the Azure storage account's location.

To have Varve look up the location when adding S3 or GCS, include `--lookup-location`.
For example, run `varve storage add s3://example-archive --s3-region us-east-1 --lookup-location`.

S3 still requires a starting region. Varve saves the region S3 returns, or keeps the one you gave if the receipt says `Location lookup skipped`.

For public S3, the lookup honors `--anonymous`. GCS always uses credentials for the lookup, even with `--anonymous`.
Azure uses the settings you supply and skips location lookup.

An ordinary add accepts the supplied region without checking it. If S3 redirects a listing to another region, live `du` can report `bucket children producer is unavailable`.
Creating an inventory can report `the listing failed because of its configuration`.

Repeat the S3 add with `--lookup-location` to check a recorded region. A mismatch reports `archive is recorded already, and its --s3-region is not the one this add would record`.
Compare `varve storage show archive` with the provider's region, then correct the record with `varve storage edit archive --s3-region REGION`.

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
