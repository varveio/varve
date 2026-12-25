# CreateStorageRequest: rules

## lookup_location

Absent means false. A Filesystem request that includes this
member is refused with `INVALID_REQUEST`, whichever value it has.

For S3, with `true` the server reads and stores the bucket's
region in place of the required stated region. If the endpoint
answers 405 or 501 or returns no region, the stated region is
kept and a successful answer includes `location_lookup_skipped: true`.
So it does for a Bucket of a protocol other than S3 and GCS,
where no lookup is made.

For GCS, with `true` the server reads the bucket's metadata
and stores what the metadata says, in lowercase: `location`,
`location_type`, and for a dual-region whose regions the
owner chose its two `data_locations`. The request's
`pricing_settings` are then not read.
`{"uri":"gs://example-results","lookup_location":true}`
for a bucket of the two regions `us-central1` and `us-east1`
is 201 with `pricing_settings` of `location` `us`, `location_type` `dual-region`
and `data_locations` `["us-central1","us-east1"]`.

The lookup reads the provider from the server, so it is made only for
a Bucket the server reads for the client that adds it
([`Storage.reader`](Storage.md#reader)). A server whose clients read a
Bucket read by the client themselves (`varve serve`) refuses `lookup_location:
true` for a Bucket that would be read by the client, by its `reader` or by
the server's default, and for one the record already has whose `reader`
is `client`, whatever `reader` the request gives. The refusal is
`INVALID_REQUEST` with the field `lookup_location`, before the provider is
asked anything: the client states the location. A server in the client's
own process, and `varve ui`'s, makes the lookup.

S3 and GCS location lookups use the credential mode of the add request.
With `anonymous: true` the lookup and its retries send no credentials.
GCS requires public access to the bucket metadata for this lookup.

A `cloud_account_id` is checked before the location is
read, as `addStorage` checks it before a repeat is compared,
and nothing is read for a request it refuses: with
`lookup_location: true`, a `cloud_account_id` that names no
cloud account and a bucket that cannot be reached, the
answer is `CLOUD_ACCOUNT_NOT_FOUND`. The recorded Bucket's
`reader` is checked before the location is read, as above.
The location is then read before the rest of a repeat is
compared, and so for a Bucket the record already has and the
server reads too: that request is a repeat
(`addStorage`), and what was read is compared with what is
recorded as the members of a request are, and is never
applied. A read that fails adds nothing and is
`STORAGE_UNREACHABLE`, with the reason `not_found`,
`access_denied` or `network`.
