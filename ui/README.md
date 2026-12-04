# Varve UI

This directory contains the React/Vite source for Varve's browser UI.
Production builds are emitted to `internal/ui/dist`, which is build output and
is not committed, and are embedded in the Go executable through the `embedui`
build tag; installed operation needs neither Node nor adjacent asset files.
Frontend work uses the Node and npm versions that `package.json` declares in
`engines` and `packageManager`.

## Component foundation

The UI adapts the MIT-licensed Shadcn Admin Kit **v2.0.0** Base UI components
and admin layout patterns. Exact source, dependency pins, attribution and
adaptations are recorded in [upstream/README.md](upstream/README.md).
This is the kit's visual foundation with Varve's existing TanStack/domain
controllers; it does not use `ra-core` or a second router/query provider.

Use `src/components/ui/` for controls, menus, sheets, fields and status regions.
`src/design.css` owns colors, spacing, responsive rules and shared variants;
`src/app/ColorSchemeProvider.tsx` owns System/Light/Dark preference. Keep one
Base UI primitive family and native semantic controls where appropriate.
Shared domain components own path identity, observation facts and metadata
editing. For the user's entry point, see [Open the browser](../docs/guide/open-the-browser.md).
Fonts stay bundled and Base UI receives the document CSP nonce through its
provider; no remote assets or inline startup script are required.

## Product routes and client state

Code-defined TanStack Router routes in `src/app/router.tsx` own URL state. A
Filesystem or Bucket is `/s/{slug}` at its root and `/s/{slug}/{prefix...}`
inside it. Slugs are unique across Filesystems and Buckets, so `StoragePage`
resolves the slug's kind before reading the suffix. Filesystem suffixes are
canonical component paths without a trailing slash. Bucket suffixes retain segment
encoding and preserve leading, repeated, and terminal slashes as literal key
bytes. The selected view and filters are URL search state, so links, reloads,
and browser Back/Forward preserve them.

TanStack Query owns remote API state, caching, cancellation, and request
deduplication. Generated wire types in `src/api/v1.gen.ts` come from
`../api/v1/openapi.yaml`; `src/app/` contains the shell and providers.

## Development server

Ordinary frontend work uses the Vite dev server, which compiles from source in
memory with hot replacement and never writes `internal/ui/dist`:

```bash
VARVE_SOCKET=/path/to/varve.sock npm run dev
```

It listens on `VARVE_UI_DEV_PORT` (default 5174) and `VARVE_UI_DEV_HOST`
(default `127.0.0.1`), proxies `/api` to `VARVE_SOCKET`, substitutes its own CSP
nonce, and answers `/ui/config` with `auth_required: false`.

It deliberately does not read `VARVE_UI_HOST`, which configures `npm run serve`:
inheriting it would publish an unauthenticated API on every interface. It does
screen each request with `screenUnauthenticatedAPI` from `proxy-policy.mjs`:
the route, query and body shapes that `server.mjs` and the Go bridge admit.
It performs no session exchange and sets no CSP response headers, and it does
not check Host or Origin, so use `npm run serve` or a production-style run before trusting
behaviour that depends on those. Binding a non-loopback `VARVE_UI_DEV_HOST`
exposes read and metadata-write access to anything that can reach it, and the
server prints a warning when you do.

### Browser checks

With `npm run dev` (or a production-style run) serving a record that holds
registered paths, run the record-home live gate and the readability gate
against its URL:

```bash
npm run check:home -- http://127.0.0.1:5174
npm run check:readability -- http://127.0.0.1:5174
```

The home gate measures rendered column alignment, row facts, horizontal
overflow and the filter and keyboard routes at 1920, 1440 and 768 px; the
readability gate measures every visible text run against 12 px and 4.5:1 in
both schemes. Its machine page and location cases need record-specific names:
`READABILITY_MACHINE=<machine-slug>` and
`READABILITY_LOCATION=<storage-slug>/<path>` (a registered location with
contents, as it appears after `/s/` in the UI's URL); without one, its cases
are skipped and printed as `SKIP`. `--out DIR` overrides the home gate's
default `${TMPDIR:-/tmp}/playwright/home-check`; repo-internal output is
refused.
`PLAYWRIGHT_CORE` selects an installed `playwright-core` module by path.
`PLAYWRIGHT_EXECUTABLE_PATH` optionally selects an existing compatible Chromium
executable instead of Playwright's downloaded browser.

With `npm run dev` running, `node scripts/control-check.mjs http://127.0.0.1:5174`
checks real computed control styles in Chromium: recipe sizes and caller
overrides, light/dark surfaces, native controls, and narrow touch targets.

The checkers add no Playwright dependency. Keep screenshots and reports outside
Git. Run them serially with other browser/build workloads in
resource-constrained environments.

## Production-style run

From this directory, install the pinned dependencies and build the bundle, then
run the foreground Go command with the `embedui` tag so it carries the UI:

```bash
npm ci
npm run build
go run -tags embedui ../cmd/varve ui --no-open
```

Without the tag the binary embeds a placeholder page instead. `make build` from
the repository root does both steps.

Open the one-time URL printed on stderr. [Open the browser](../docs/guide/open-the-browser.md) shows how to start and stop a session.

## Separate development proxy

For a frontend-only static-build loop that does not rebuild Go, start an
existing `varve serve` process and run:

```bash
npm run serve
```

`npm run serve` rebuilds the production bundle, then the development launcher
prints its own one-time URL and proxies the same narrow API subset. It does not
provide HMR. Override its Unix socket with `VARVE_SOCKET`, or target an HTTP(S)
API with `VARVE_ENDPOINT`.

Pass `--no-auth` to either development command to disable bootstrap/session
authentication: `npm run start -- --no-auth` or `npm run serve -- --no-auth`.
The proxy still enforces its exact Host/Origin policy and narrow route allowlist.

The development proxy binds `127.0.0.1:4173` by default. `VARVE_UI_PORT` changes
the port. `VARVE_UI_HOST` may deliberately expose this development-only proxy.
A non-loopback bind also requires `VARVE_UI_AUTHORITY`, the exact browser-visible
host (or IP) and optional matching port accepted in Host and Origin headers. The
launcher prints a warning because resource metadata becomes network-visible:

```bash
VARVE_UI_HOST=0.0.0.0 VARVE_UI_AUTHORITY=192.0.2.20:8080 VARVE_UI_PORT=8080 npm run serve
```

### Run the API and UI together

From the repository root, copy the template and install the UI packages:

```bash
cp .env.dev.example .env.dev
npm ci --prefix ui
```

Set `VARVE_HOME` in `.env.dev` to your record's directory. The root
`Procfile` gives Overmind the API and UI commands; use it in the foreground:

```bash
make dev
```

Ctrl-C stops both processes. For a background session, use `make dev-start`;
`make dev-status` reports it and `make dev-stop` stops it gracefully. Overmind
uses `/tmp/varve-overmind-$UID.sock` by default; set `OVERMIND_SOCKET` when
invoking Make to use a different per-user socket.

`make dev` runs the Vite dev server, which binds `127.0.0.1:5174` by default and
takes `VARVE_UI_DEV_HOST` and `VARVE_UI_DEV_PORT` — not `VARVE_UI_HOST`,
`VARVE_UI_PORT`, or `VARVE_UI_AUTHORITY`, which configure `npm run serve`. Open
`http://127.0.0.1:5174/`, or set `VARVE_UI_DEV_HOST` to reach it from another
machine, understanding that the dev server performs no session authentication.

### Connect directly from the host or LAN

To open the development UI through the container's network address instead of
an editor-managed localhost port forward, first find its IPv4 address:

```bash
ip -4 -o addr show scope global
```

Then bind the proxy on every container interface and set
`VARVE_UI_AUTHORITY` to the exact host and port that the browser will use. For
example, if the container address is `192.168.107.2`:

```bash
VARVE_SOCKET=/absolute/path/to/varve.sock \
VARVE_UI_HOST=0.0.0.0 \
VARVE_UI_AUTHORITY=192.168.107.2:4173 \
VARVE_UI_PORT=4173 \
npm run serve -- --no-auth
```

Open the plain `http://192.168.107.2:4173/` URL printed by the launcher.
With `--no-auth`, anyone who can reach this listener can read and edit the
record, add a disk and write a marker file at its top, write inventory listings
into a folder under the record's home, and list storage using the server's
credentials. The authority is exact: opening
the same listener through `localhost`, another IP, or another port is rejected.
Direct exposure has no TLS or multi-user authentication, so use it only on a
trusted private network and stop the process when finished.

## Checks

```bash
npm run generate:api:v1  # only after api/v1/openapi.yaml changes
npm run verify
npm run build
```

`npm run verify` runs `npm run check` (TypeScript and OpenAPI type freshness)
and `npm test`.
