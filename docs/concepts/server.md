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

The browser server gzips its answers for a browser that accepts gzip,
but never the one that carries the session token. No flag changes this,
and a compressing proxy in front passes them through as they are.

### Behind a proxy

The browser listener binds a loopback address by default, and a proxy
on the same machine can forward to it. Name the public host with
`--allowed-host`. Varve checks the `Host` and `Origin` of each request.

With `--base-path /PREFIX`, Varve answers only under that path. The
page, its files and its API calls all carry the prefix, so the proxy
passes the path through unchanged.

A container has no proxy on its own machine. There, `--listen` takes
another address, such as `0.0.0.0:8080`, only with `--read-only` and
`--allowed-host`. Varve serves plain HTTP, so TLS ends at the proxy or
load balancer in front. `/ui/health` under the base path answers a
probe without a session.
[The rules of `varve ui`](../../api/v1/spec/cli/commands/ui.md).

### A read-only server in the browser

`varve ui --read-only` refuses every edit and reads no storage. The
browser then sorts what it offers by one rule: does the control edit
what the record says about a path or a machine?

- **Edits of the record:** a description, tags and attributes,
  registering a path, a storage's saved views and featured tag keys.
  The browser hides these, unless the site file shows them.
- **Everything else:** Add storage, Settings, setup, Refresh and live
  listing, making, importing, resuming and removing an inventory, a
  machine's mounts and Overview, cloud accounts, and where the server
  keeps its files. The browser never shows these on such a server.

It reads no inventory kept in an object store, so a visitor costs a
Bucket's owner nothing; what `varve inventory analyze` stored of one is
still shown. Varve reads the other inventories for two requests at a
time, each for at most 2 minutes and a bounded number of objects
([the bounds](../../api/v1/spec/api/schemas/Server.md#a-read-only-server)).

It keeps at most 64 MiB of answers. Each of four open inventories, and
each read in progress, adds up to 1 GiB of key indexes, 48 MiB of page
indexes and its parts' footers; a read also holds about 128 MiB of
buffers and its answer. Another process's write clears the answers.

When the record holds exactly one storage, the browser leaves out the
sidebar and opens that storage at the root address. One bar above the
page then carries the Varve logo, the Read-only badge, the documentation
link and the notice's links and button. It stays in view and shows
a lost connection. On a narrow screen the links move into a
menu, and on a phone the button does too. The notice's text is a line
under the bar. Beside a sidebar the notice is one line of text and
links, its button drawn as a link. The footer holds only the site
file's text and links.

### The site file

`varve ui --site FILE` reads a small JSON file from whoever hosts the
instance. It holds a notice for the top of every page, a footer for
the bottom, and a title and description for link previews, as plain
text and `https://` links. Varve never treats them as markup. The page
reads the file's content before anyone signs in, so put nothing
private in it.

On a read-only server the file can set `read_only.controls` to `show`.
The browser then shows the edits of the record as an install of your
own would. Each edit still goes to the server, which refuses it, and
the browser says the change was not saved: in a line at the foot of the
page and where the control shows its own errors, in the file's
`save_message` or its own words. The page keeps showing what the
record holds.

Tags and attributes say how the data is best shown, and travel with it.
The site file says who hosts this instance and on what terms, and stays
with the deployment.
[The site file's members and rules](../../api/v1/spec/cli/commands/ui.md#the-site-file).

## Example

On `devbox`, Dana has `archive` in a served record. A second terminal
that uses the server's socket sees that same Bucket. A command on
another machine without an endpoint opens that machine's own record.

## What it does not do

Varve does not end TLS, limit request rates or read `X-Forwarded-`
headers. A record that can be changed is never served on an address
that is not loopback.

A read-only server keeps nothing a visitor types, not even for the
visit. The site file takes no markup, images or styles.

A browser session leaves a Bucket's S3-compatible endpoint, AWS profile
and cloud account to the CLI: Add storage gives you the command.

## Related

- [Open the browser](../guide/open-the-browser.md)
- [Serve the browser behind a proxy](../guide/serve-behind-a-proxy.md)
- [Serve a record](../guide/serve-a-record.md)
- [Connect to a server](../guide/connect-to-a-server.md)
