# The server

Varve commands open the local record directly unless you give them an
endpoint. A server lets other terminals and programs work with one
record, so writes from one client become visible to the others. The
browser has its own listener and can use a local or served record.

## How it works

`varve serve` opens a Unix socket or, on Windows, a named pipe. Only
the account running Varve can open it. A client under that account
can use it without a token.

A loopback TCP listener also accepts clients under other accounts on
the machine. Each request needs a bearer token from `serve-token`.
The server keeps that file in the record's home and reuses it when it
restarts. See the [serve reference](../reference/cli/serve.md).

The API listener checks the request's `Host` against its bound address,
`localhost`, and any extra names you allowed. It refuses requests that
carry an `Origin` header. For when a CLI client sends a token from its
environment, see the [environment reference](../reference/environment.md).

### The browser session

The launch URL from `varve ui` contains a short-lived token. It can
start one session when the tab opens it within two minutes. The tab
keeps that session for the life of the browser server.

If a new tab refuses the launch URL, see [Troubleshooting the browser session](../guide/troubleshooting.md#varve-ui-could-not-connect).
With `--insecure-no-auth`, anyone who can reach the browser port can
read and edit the record. See the [ui reference](../reference/cli/ui.md).

The browser server sends its answers gzipped to a browser that accepts
gzip. No flag turns this on or off. A proxy or load balancer in front
that compresses passes such an answer through as it is.

## Example

On `devbox`, Dana has `archive` in a served record. A second terminal
that uses the server's socket sees that same Bucket. A command on
another machine without an endpoint opens that machine's own record.

## What it does not do

A browser session leaves the S3-compatible endpoint, AWS profile and
cloud-account link to the CLI. The Add storage form gives you a command
you can use in a terminal connected to the same record.

## Related

- [Open the browser](../guide/open-the-browser.md)
- [Serve a record](../guide/serve-a-record.md)
- [Connect to a server](../guide/connect-to-a-server.md)
