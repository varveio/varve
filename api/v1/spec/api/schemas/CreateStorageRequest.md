# CreateStorageRequest: rules

## lookup_location

Absent means false. A Filesystem request that includes this
member is refused with `INVALID_REQUEST`, whichever value it has.

For S3, with `true` the server reads and stores the bucket's
region in place of the required stated region. If the endpoint
answers 405 or 501 or returns no region, or for Azure Blob
where no lookup is made, the stated settings are kept and a
successful answer includes `location_lookup_skipped: true`.

For GCS, with `true` the server reads the bucket's metadata
and stores what the metadata says, in lowercase: `location`,
`location_type`, and for a dual-region whose regions the
owner chose its two `data_locations`. The three members of
the request are then not read.
`{"kind":"bucket","protocol":"gcs","lookup_location":true,"settings":{"bucket":"example-results"}}`
for a bucket of the two regions `us-central1` and `us-east1`
is 201 with `location` `us`, `location_type` `dual-region`
and `data_locations` `["us-central1","us-east1"]`.

For GCS, the metadata is read with the credentials of the server's
own environment, whatever `anonymous` says in the request
or on the Bucket recorded: it is one of the two exceptions
that `Storage.anonymous` names. For S3, the region is read as
a listing of the Bucket in the request would be, unsigned
when the request says `anonymous: true`.

A `cloud_account_id` is checked before the location is
read, as `addStorage` checks it before a repeat is compared,
and nothing is read for a request it refuses: with
`lookup_location: true`, a `cloud_account_id` that names no
cloud account and a bucket that cannot be reached, the
answer is `CLOUD_ACCOUNT_NOT_FOUND`. The location is then
read before a repeat is compared, and so for a Bucket the
record already has too: that request is a repeat
(`addStorage`), and what was read is compared with what is
recorded as the members of a request are, and is never
applied. A read that fails adds nothing and is
`STORAGE_UNREACHABLE`, with the reason `not_found`,
`access_denied` or `network`.
