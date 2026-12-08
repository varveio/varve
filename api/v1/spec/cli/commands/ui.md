# varve ui: rules

`varve ui` serves the browser's pages and the API routes they call on one HTTP listener. These rules say which address it binds, which requests it answers, and under which path.

## The listen address

- Without --listen, Varve binds `127.0.0.1:7400`, or a free loopback port when that port is taken. An explicit --listen address that cannot be bound is an error.
- HOST is an IP address or `localhost`. Any other name is refused, with every flag.
- A loopback address and `localhost` are accepted with every flag.
- Any other address, `0.0.0.0` and `[::]` included, is accepted only with --read-only and at least one --allowed-host.
- A refusal is a usage error, exit 2. Its message begins `varve listens on this machine only` and names each of the two flags that is missing.
- No flag serves a record that can be changed on an address that is not loopback.
- The listener speaks plain HTTP. Where a browser needs HTTPS, a proxy in front ends TLS.
- The session rules are the same on every address. Without --insecure-no-auth, each API request needs the session that the launch URL starts.

## The Host and Origin of a request

Varve refuses a request whose `Host` it does not answer for as `FORBIDDEN`, before it looks at the path. Only [the health route](#the-health-route) is answered first. It answers for these, and for no other:

| Name | Answered with | On a listen address |
|---|---|---|
| the bound address | the bound port | that is loopback |
| `localhost` | the bound port | that is loopback |
| --allowed-host `HOST:PORT` | that port | of either kind |
| --allowed-host `HOST` | the bound port, port 80, port 443, or no port | of either kind |

On a listen address that is not loopback, Varve answers for the --allowed-host names alone: not for the address it bound, and not for `localhost`.

A `Host` without a port means port 80. A proxy that ends TLS forwards the `Host` the browser sent, which has no port or the default port of its scheme.

Varve refuses a request with more than one `Origin`, or with an `Origin` that is neither `http://` nor `https://` followed by the request's `Host`, as `FORBIDDEN`. The default port of the `Origin`'s scheme, 80 for `http://` and 443 for `https://`, is the same as no port, in the `Origin` and in the `Host`. Any other port is spelled alike in both.

Varve never reads `Forwarded` or any `X-Forwarded-` header.

## The path of a request

Varve matches the base path and every route on the path as the request spells it, percent-escapes included. An escaped form of the base path, of a route, of a file's name or of a `/` names none of them, and neither does a form with a `.` or `..` segment, a doubled `/` or another case. Such a request is answered 404, or under `/api/` refused as an operation the browser may not call. It is `FORBIDDEN` first when its `Host` is not answered for. So a proxy in front that admits or refuses by the literal path reads a request as Varve does. Only a page of the browser under `/s/` takes escapes, in the names of folders.

## The base path

--base-path takes `/PREFIX`: one or more segments, each of ASCII letters, digits, `.`, `_`, `~` and `-`, and none of them `.` or `..`. One trailing slash is dropped. An empty value and `/` mean no base path. The first segment is not `s`, `setup`, `settings`, `add-storage` or `inventories` in any case, which name pages of the browser. Any other value is a usage error, exit 2.

With a base path, an admitted request is answered by its path:

| Request path | Answer |
|---|---|
| `/PREFIX` | 308 to `/PREFIX/`, keeping the query |
| under `/PREFIX/` | what the same path without the prefix answers when there is no base path |
| any other, `/PREFIXother` included | 404 |

The page, its files, `/ui/config`, `/ui/session` and `/api/v1` are all under the prefix, and the launch URL Varve prints ends in `/PREFIX/`. A proxy in front passes the path through unchanged. Varve sets no cookie. The API under the prefix is the HTTP contract's, and its answers hold no address.

## The health route

`GET` or `HEAD` of `/ui/health`, under the base path when there is one, answers 200 with `{"status":"ok"}` and `Cache-Control: no-store`. It needs no session, reads nothing of the record, and is answered whatever the request's `Host` and `Origin`: a probe names the address it dials. Another method is 405.
