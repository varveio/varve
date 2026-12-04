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

Match the saved address to your bucket. These commands check the record
only. Your first listing uses your credentials for a private bucket.

## Next

- [List a whole storage](list-a-storage.md)
- [Add a disk](add-a-disk.md)
- [Record a cloud account](record-a-cloud-account.md)
