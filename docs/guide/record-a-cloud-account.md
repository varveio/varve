# Record a cloud account

Track which Buckets belong to an AWS account, Google Cloud project or Azure subscription.

## Before you begin

Use an existing private Bucket. The example uses `archive`. For a
trial, add its sample address to a fresh [practice record](../concepts/record.md#example).

<!-- example: seed=empty -->
```sh
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
```

## 1. Add the cloud account

Give it a display name and provider (`aws`, `gcp` or `azure`). For AWS,
you can name a profile on the machine that runs Varve. The record
stores the profile name and keeps no credentials.

<!-- example: continue -->
```console
$ varve cloud-account add 'Lab AWS' --provider aws --slug lab-aws --account-id 123456789012 --s3-profile lab
Added cloud account lab-aws
…
Profile:     lab
…
```

The provider's ID is optional.

## 2. Link the Bucket

The edit replaces any existing link. A private S3 Bucket with no profile
of its own uses the linked account's profile for reads.

<!-- example: continue -->
```console
$ varve storage edit archive --cloud-account lab-aws
Updated archive
```

## Check it worked

List the recorded cloud accounts. Varve counts the linked Buckets in
your record.

<!-- example: continue -->
```console
$ varve cloud-account list
SLUG     NAME     PROVIDER  ACCOUNT-ID    BUCKETS
lab-aws  Lab AWS  aws       123456789012        1
```

The example account now has one linked Bucket.

## Next

[Change a storage's settings](change-storage-settings.md)
