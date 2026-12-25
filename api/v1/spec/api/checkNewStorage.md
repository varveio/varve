# checkNewStorage: rules

The body is checked as `addStorage` checks the same members, except that `options.region` can be left out. An S3 Bucket without one is asked for in `us-east-1`. When it is read there, `suggested_options` gives that region.

The server lists one short page at the root of the Bucket. The provider can charge for it, and the options that cost are taken. It uses the credentials a live read of the Bucket would use. It waits five seconds, retries included, and then answers `network`.

A server whose clients read some Buckets themselves refuses such a Bucket, with `INVALID_REQUEST`, the `field` `uri` and the `reason` `client_reader`. That is a Bucket recorded at the address with the reader `client`, or one not recorded when `Server.default_bucket_reader` is `client`. No other setting of a recorded Bucket is used.

Nothing is written to the record.
