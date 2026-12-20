# Package map

Follow one operation from the command to the component that owns its result. The CLI
chooses the target and formats the answer.

The server translates between wire and domain types. The in-process backend assembles
the record and storage readers. Start with the [command entry point](../../cmd/varve),
[CLI](../../internal/cli), [server](../../internal/server) or
[backend](../../internal/service/backend.go).

## Requests and contracts

The CLI calls the typed client for the operation. Its local and HTTP execution paths
share the operation's semantics. Keep SQLite out of the CLI.

The HTTP client lives in [apiclient](../../internal/apiclient). For commands that make
additional calls, see the
[one-command rule and its exceptions](../../api/v1/spec/cli/one-command-one-operation.md).

Edit the [CLI fragments](../../api/v1/cli/), [OpenAPI fragments](../../api/v1/openapi/)
and applicable [provider definitions](../../api/v1/providers/). The
[contract prose](../../api/v1/spec/README.md) owns the shared rules.

Run `make generate` to rebuild the machine-readable bundles, generated types, help and reference
pages. See [generated Go types](../../internal/apiv1), the
[help generator](../../internal/cli/helpgen) and
[generation instructions](../../CONTRIBUTING.md#generated-code).

The CLI owns path-map translation and shell-facing rendering. The transport packages
share the local access checks for loopback TCP, Unix sockets and Windows named pipes
with the server.

The server hosts the [embedded UI](../../internal/ui) built from the
[browser sources](../../ui). See the [loopback checks](../../internal/loopback) and
[Windows named pipe transport](../../internal/npipe).

## Record and storage

[Storage](../../internal/storage) owns domain operations and defines the interfaces it
needs from the record and readers. [Storage paths](../../internal/storagepath) supplies
path operations.

[SQLite](../../internal/sqlite) implements persistence, including migrations, sqlc
queries, protected opens and publication transactions.
[Observation](../../internal/observation) supplies the measurement types.
[pathquery](../../internal/pathquery) reads the search syntax of `filter.query` into filter
members and a condition it evaluates for each path, checked against
[the shared table](../../api/v1/spec/api/filter-query.golden.json). It reads a usage
report's `query` with the same parser and the fields of a file, checked against
[its own table](../../api/v1/spec/api/usage-query.golden.json). Its one
table of built-in words names the fields of both queries and of `sort` alike.

[pathcond](../../internal/pathcond) holds what a query shares with the repository that
answers it: the row condition, the bounds and sort fields, and the key grammar. It
imports neither storage nor SQLite, so pathquery depends on no repository. Storage
re-exports its names.

[Service](../../internal/service) wires those components into the in-process backend.
It also adapts live and saved listings for browsing, usage, grouping and range updates.

OS operations on a local disk belong in [localfs](../../internal/localfs). Mount tables
and APFS firmlinks live in [mounts](../../internal/mounts). Windows handle operations
and file URI parsing have their own packages. [winhandle](../../internal/winhandle) ·
[fileuri](../../internal/fileuri)

## Swath and read engines

Swath supplies listing, sorted listing files, rooted reads and the per-prefix disk
tally. Varve defines which roots and paths a read may serve, how to interpret missing
facts and when a result becomes visible in the record.

- [swathlist](../../internal/swathlist) manages the child lister and its workspace. Varve decides which attempt owns the files and which ended listings to retain.
- [swathsource](../../internal/swathsource) adapts live and inventory readers. [swathremote](../../internal/swathremote) opens remote listing stores. Its anonymous reader supplies unsigned clients to Swath’s pinned object readers for first measurements from remote inventories.
- [usage](../../internal/usage) builds storage and machine reports, and counts a Bucket listing into stored totals. [pathshape](https://github.com/varveio/pathshape) discovers path patterns, and [stored_patterns.go](../../internal/storage/stored_patterns.go) encodes stored Bucket summaries. [objprice](../../internal/objprice) prices measured Bucket objects.

The [acceptance suite](../../acceptance/README.md) exercises the assembled application
through the built binary.
