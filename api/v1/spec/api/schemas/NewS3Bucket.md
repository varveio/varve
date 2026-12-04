# NewS3Bucket: rules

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
compared as `addStorage` says.

## path_style

Addressed so, a signed
request goes to the host its user gave, and not to a name
made of the bucket's name and that host. A host is loopback
when it is `localhost`, or an address in `127.0.0.0/8` or
`::1`; a name is not resolved. An `https` endpoint, an
`http` endpoint on loopback and a Bucket with no endpoint
keep `false`. A `path_style` that is given is stored as it
is given, whatever the endpoint, and a repeat that leaves
it out is no conflict (`addStorage`).
