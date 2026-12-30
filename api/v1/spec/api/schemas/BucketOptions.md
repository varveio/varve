# BucketOptions: rules

[`listProtocols`](../../../openapi/paths/protocols.yaml) says which options
the Buckets of each protocol take, and which they need. An option it does not list for
the Bucket's protocol is refused with `INVALID_REQUEST`, its `details.field`
naming the option, as `options.region`. So is a value the option does not take.

An option the machine that reads must choose for itself, such as the file of
its credentials or of a certificate authority, is in no protocol's list. That
machine's environment gives it.

An option left out is not stored, and has its protocol's default. `path_style`
at an endpoint is the exception ([below](#path_style)).

## What can change

`updateStorage` changes any option but these:

- One with `ProtocolOption.identity`, which says which Bucket this is. Of the options so far that is `endpoint_url`.
- `region`, to one in another AWS partition, for a Bucket with no `endpoint_url`.
  The same name there is another bucket
  ([`addStorage`](../addStorage.md#which-storage-it-is)).

Both are refused with `INVALID_REQUEST` and the option's field.

## endpoint_url

Its scheme is `https`, or
`http` to whatever host it names: a plain `http` endpoint is
taken as it is given, and a client sends one only when its
user gave it. An endpoint is refused whatever the scheme, as
`INVALID_REQUEST`, when its host, as an HTTP client dials it
(a host with a character outside ASCII mapped by the IDNA
lookup rules of UTS #46), is a link-local or unspecified
address (`169.254.0.0/16`, `fe80::/10`, `0.0.0.0`, `::`, an
IPv4 address mapped into IPv6 included), the instance
metadata service's IPv6 address `fd00:ec2::254`, or a
numeric address in a form other than its canonical one: a
host whose last label, one trailing dot dropped, is decimal
digits or `0x` and any hexadecimal digits, letters in either
case, and that is not an IPv4 address written as four
decimal numbers without leading zeros or an IPv6 address
(`2852039166`, `0xa9fea9fe`, `0251.0376.0251.0376`,
`169.254.169.254.`, `s3.example.0x`). A name is not
resolved. Requests to an `http` endpoint are not
encrypted, and nothing vouches for the service that answers
them. Whoever is on the network path reads each request
and its answer: the ID of the access key, the signature and
any session token, the names and sizes listed, and any
listing file read. They may change either, and send a
request again while its signature holds. The secret key is
never sent. A proxy named in `HTTP_PROXY` receives these
requests whole; list the host in `NO_PROXY` to send them
directly. Nothing else differs from `https`: a redirect
to another scheme is not followed, the credentials are
found as for any Bucket, and the endpoint is stored and
compared as
[`addStorage`](../addStorage.md#which-storage-it-is) says.

## path_style

With `path_style` true, a request names the bucket in the path of its URL.
With false, the bucket's name goes before the host.

A new Bucket with an `endpoint_url` and no `path_style` is stored with
`path_style: true`, so that requests go to the host its user gave. A Bucket with
no endpoint and no `path_style` is read with false, and nothing is stored.
A `path_style` that is given is stored as it is given.

`updateStorage` can change it. Null gives the Bucket its default again:
at an endpoint `path_style: true` is stored, and without one the option is removed.

## Options that name a credential

An option of class `credential_ref` holds the name of a credential, never the
credential: `profile` names a profile of the AWS shared configuration, and
`token_env` the environment variable that holds a Vercel Blob store's token.
Each keeps the rule of [`AWSProfile`](../../../openapi/components/schemas/AWSProfile.yaml): 1 to 128 characters, with no white space and no control character.
The machine that reads the Bucket ([`Storage.reader`](Storage.md#reader))
looks it up. A read-only server leaves these options out of what it shows.

## Options that cost

An option with `ProtocolOption.costs`, such as `requester_pays` or
`billing_project`, can charge the requests to the reader's own account.
A public read of a Bucket the record does not hold takes none of them.
