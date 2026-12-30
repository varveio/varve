# Add a bucket at an S3-compatible store

Record a bucket from Backblaze B2, Cloudflare R2, Tigris or your own
S3-compatible endpoint.

## Before you begin

Get your bucket name, endpoint, signing region and key from the store.
To try the sample settings, use a fresh [practice record](../concepts/record.md#example).
Set up the credentials for S3 as in [Add a bucket](add-a-bucket.md).

| Store | Endpoint | Region | Addressing |
| --- | --- | --- | --- |
| Backblaze B2 | `https://s3.REGION.backblazeb2.com` | The bucket's region | The default works. |
| Cloudflare R2 | `https://ACCOUNT_ID.r2.cloudflarestorage.com` | `auto` | The default works. |
| Tigris | `https://t3.storage.dev` | `auto` | Add `--no-s3-path-style`. |
| Your own store | The store's HTTPS endpoint | The store's signing region | Add `--no-s3-path-style` if the store expects the bucket in the host name. |

At an endpoint, Varve puts the bucket name in the URL path unless you say
otherwise. You can change it later with `varve storage edit`.

## 1. Record the endpoint

In the browser, **Add storage** names these stores and MinIO. Choose one
to get its command with the endpoint filled in.

Choose the command for your store. Replace the sample bucket name,
slug and endpoint with your own. Use HTTPS so that later requests
carry credentials over an encrypted connection.

The address is the bucket's name alone. Varve refuses a port or a credential in
it, as in `s3://photos:9000`, and takes a colon only for the bucket of a Ceph
tenant, `s3://TENANT:BUCKET`, with its endpoint.

For Backblaze B2, use the endpoint and region shown for the bucket.
Varve saves the endpoint and region in the record.

<!-- example: seed=empty -->
```console
$ varve storage add s3://example-archive --endpoint-url https://s3.us-west-004.backblazeb2.com --s3-region us-west-004 --slug archive
Added Bucket archive
…
Cost estimate:          at Backblaze B2 pay-as-you-go list prices
…
stderr> …
```

For Cloudflare R2, use the endpoint for your account.

<!-- example: seed=empty -->
```console
$ varve storage add s3://example-archive --endpoint-url https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com --s3-region auto --slug archive
Added Bucket archive
…
Cost estimate:          at Cloudflare R2 list prices
…
stderr> …
```

For Tigris, use the shared Tigris endpoint.

<!-- example: seed=empty -->
```console
$ varve storage add s3://example-archive --endpoint-url https://t3.storage.dev --s3-region auto --no-s3-path-style --slug archive
Added Bucket archive
…
Cost estimate:          at Tigris Global / Single-Region list prices (placement assumed); this Bucket's actual placement may cost more
…
stderr> …
```

For these three services, a short address fills in the endpoint and the
region. `t3://` or `tigris://` names a Tigris bucket and needs nothing
more. `b2://` names a Backblaze B2 bucket: give `--s3-region`, or Varve
asks Backblaze for the endpoint with your key. `r2://` names a Cloudflare
R2 bucket and takes your account ID from `CLOUDFLARE_ACCOUNT_ID`. Varve
records each as an `s3://` Bucket at that endpoint, and you can use the
short address wherever you name the Bucket.

<!-- example: seed=empty -->
```console
$ varve storage add t3://example-archive --slug archive
Added Bucket archive
…
stderr> …
$ varve show t3://example-archive
…
```

For your own store, use the same command with its settings from the
table. For accepted endpoints and flags, see the
[endpoint rules](../../api/v1/spec/cli/commands/storage-add.md).

## 2. Trust a private certificate authority

Skip this step if a public authority signed the store's certificate.
A store on your own network often has a certificate from a private
authority, which Varve does not trust. Varve then reports only
`the provider could not be reached`.

Set `AWS_CA_BUNDLE` to the file that holds the authority's certificate in
PEM form, such as `AWS_CA_BUNDLE=/etc/ssl/store-ca.pem`. Varve trusts it
in addition to your system's authorities.

Set it in the environment of every command that reads the bucket, and of
`varve serve` and `varve ui`. A command that connects to a server uses the
server's environment.
If a read still fails, see [Troubleshooting](troubleshooting.md#the-provider-could-not-be-reached-over-https).

## Check it worked

Check the saved endpoint for your store. Here is the Tigris example.

<!-- example: continue -->
```console
$ varve storage show archive
…
Endpoint URL:           https://t3.storage.dev
…
```

The endpoint should match the one you supplied. For the meaning of
`Cost estimate`, see [Cost estimates](../concepts/cost-estimates.md).

## Next

[List a whole storage](list-a-storage.md)
