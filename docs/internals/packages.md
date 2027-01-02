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

Edit the [CLI fragments](../../api/v1/cli/) and [OpenAPI fragments](../../api/v1/openapi/). The
[contract prose](../../api/v1/spec/README.md) owns the shared rules.

Run `make generate` to rebuild the machine-readable bundles, generated types, help and reference
pages. See [generated Go types](../../internal/apiv1), the
[help generator](../../internal/cli/helpgen),
[contracttool](../../internal/contracttool),
[speccheck](../../internal/speccheck),
[wire](../../internal/wire),
[extid](../../internal/extid),
[buildinfo](../../internal/buildinfo) and
[generation instructions](../../CONTRIBUTING.md#generated-code).

The CLI owns path-map translation and shell-facing rendering. The transport packages
share the local access checks for loopback TCP, Unix sockets and Windows named pipes
with the server.

The server hosts the [embedded UI](../../internal/ui) built from the
[browser sources](../../ui). See the [loopback checks](../../internal/loopback) and
[Windows named pipe transport](../../internal/npipe).

## Record and storage

[Storage](../../internal/storage) owns catalog, registration, refresh and inventory
lifecycle operations and defines the interfaces it needs from the record and readers.
[Storage paths](../../internal/storagepath) supplies path operations.
Storage also holds [what Varve adds to each Swath protocol](../../internal/storage/provider.go):
the flags of its options, the options it requires and its pricing settings. A protocol
new in Swath needs no entry there.

[Explore](../../internal/explore) owns read-only exploration and reads the record only
through `explore.Store`. It browses, resolves Bucket folders, reads public Buckets, and
answers usage reports, path patterns, live reads and grouped path read models. It keeps
its own cursor keys and a one-slot cache of inventory levels.

Explore imports storage. Neither storage nor SQLite imports explore.

[SQLite](../../internal/sqlite) implements persistence, including migrations, sqlc
queries, protected opens and publication transactions.
[Observation](../../internal/observation) supplies the measurement types.
[pathquery](../../internal/pathquery) reads the search syntax of `filter.query` into filter
members and a condition it evaluates for each path, checked against
[the shared table](../../api/v1/spec/api/filter-query.golden.json). It reads a usage
report's `query` with the same parser and the fields of a file, checked against
[its own table](../../api/v1/spec/api/usage-query.golden.json). Its one
table of built-in words names the fields of both queries and of `sort` alike.

[quantity](../../internal/quantity) reads the sizes, durations and times a person types,
in [their one grammar](../../api/v1/spec/quantities.md): the CLI's flags, a query and a
report format's options all read them by it.

[pathcond](../../internal/pathcond) holds what a query shares with the repository that
answers it: the row condition, the bounds and sort fields, and the key grammar. It
imports neither storage nor SQLite, so pathquery depends on no repository. Storage
re-exports its names.

[Compose](../../internal/compose) wires the storage service, explore service, listing
reads, listing runner, refresher, observer, lister, importer, receiver, drop-offs, and
deleter over store interfaces (`compose.Store` and `compose.Record`). It also holds the
shared live-listing decorator (`LiveListingOff`), live-refusal helpers (`RefuseLive`,
`RefuseLiveResolver`), and bounded usage limits (`BoundedUsageLimits`, `ReadOnlyDatasets`).
[A test](../../internal/compose/deps_test.go) fails if compose depends on the SQLite
adapter, a SQLite driver, or service.

[Service](../../internal/service) opens the local SQLite record and calls compose to
assemble the in-process backend, the local server, and the read-only server. [listingread](../../internal/listingread) adapts
live and saved listings for browsing, usage, grouping, imports, received listings
(`Reads.ReadReceived`, and `Reads.ReadReceivedRemote` for one a host keeps in an object store) and range updates (`OpenLiveBucket`); service builds its reads once (`listingread.New`) over the record's inventory in use.
`Reads.Inbox` gives the inbox of a receiver, which copies a client's listing below the lister's
root.

listingread reads the record only through storage's interfaces:
[a test](../../internal/listingread/deps_test.go) fails if it depends on the SQLite adapter,
the server or service, or a package below them. `Options.OpenLive` opens every live listing
of a Bucket the reads make, and `Options.LocalOnly` refuses every inventory kept in an object
store. `Options.OpenRemote` opens the listings in an object store for a host with a store of its
own, which wraps its objects with `swathremote.OpenObjectsFrom`. A signed read asks it for external
locations too. Reads built with one `Options.CursorSecret` take each other's cursors; without it each
`New` signs with a random key. `Options.Datasets` gives the reader's limits of the listings
the reads open, and a runner measures its inventories with them (`Reads.DatasetLimits`).
`Options.Admit` makes the reads of a saved listing that they make wait for
[admission](#reads-that-wait-for-admission). The tests of service and listingread share the
Swath listings under test and their fixtures in [swathtest](../../internal/swathtest).

Four reads of a saved listing are outside `Options.Datasets`:
[the list](#reads-that-wait-for-admission) is with the reads that wait for admission.

[listingrun](../../internal/listingrun) runs each listing of the inventory lister in a Swath
child under the home it is given (`listingrun.New`), started as the program `Options.Program`
resolves for each attempt, in the environment `Options.Environment` returns and nothing else
of the process's; service composes it with the record's resolved home, this executable as
`os.Executable` finds it at each attempt, and its whole environment.
[listingrun's test](../../internal/listingrun/deps_test.go) refuses the same
dependencies.

[dropoff](../../internal/dropoff) keeps the drop-offs of one folder: it reserves them, receives
the files of an `upload`, holds one for its commit, and removes what is over. Its state is the
folder and its file locks alone, so it needs no store. It asks the composition one question of the
record, whether a drop-off is over (`Options.Over`). The composition also gives it the folder, the
kinds it offers with their bounds (`Options.Offers`) and the clock. Storage commits through its own
interface `storage.DropOffs`, which dropoff implements, so storage does not import it.
[The files of a drop-off](inventories.md#the-drop-off-folder)

The server reads the record through `Store`, the type of `Backend.Store`, which it
declares in [store.go](../../internal/server/store.go). Its methods are grouped by kind
of read: storages, machines, cloud accounts, paths, tags, path queries, inventories and
status. The server declares the types of `Backend.Lister`, `Receiver`, `DropOffs` and
`InventoryDeleter` as interfaces too ([server.go](../../internal/server/server.go)). A host that
keeps its inventories elsewhere gives its own, which decide by the rules storage exports for them
([inventory_validation.go](../../internal/storage/inventory_validation.go)), and
`Backend.InventoryLocation`, which says where an inventory put in use or named by a refresh is read.
Writes go through the storage service (`Backend.Service`), and read-only
exploration goes through the explore service (`Backend.Explore`). A `Backend` with a
`Service` needs an `Explore` too, which resolves the paths its operations name:
`NewLoggedHandler` panics without one. `NewLoggedHandler` serves one `Backend`.
`NewBoundHandler` builds the routes once and serves each request over the `Backend` its
bind function returns, for a server that holds many records. It refuses a read-only
`Backend`, one without a `Service`, whose cursor secret seals the anchors of its path
cursors and signs its refresh plans, and one with a `Service` and no `Explore`. A plan
begun over one `Backend` is refused over one whose `Service` has another secret.
[`PlanUses`](../../internal/server/plan_uses.go) records which plans completions used. A
`Backend` that gives none shares the handler's own, in memory, which past its bound of used
plans ends the plans that expire first, whichever `Backend` they were begun over. A plan
expires by the clock of `Backend.Refresher`. `NewLimitedBoundHandler` takes the host's
`HandlerLimits`: a lower send allowance, and `PlanSecret`, with which the handlers of one host
accept each other's refresh plans. The `varve` command sets neither. Its forwarding methods are generated from
`apiv1.StrictServerInterface` by [boundgen](../../internal/server/boundgen).

`storage.New` takes no default for what a service would otherwise take from the process
that runs it. A composition must give the host name, the lookup of a new Bucket's location
and a cursor secret, or `New` refuses it. `explore.New` requires a store, who reads a
Bucket (`Readers.Placement`) and a cursor secret, from which it derives its entry and
public-bucket cursor keys. The server seals
path-cursor anchors with the key `Service` derives from its own secret. Service gives this
machine's name, the provider lookup and one secret of the process to both services.
The server reports the build its composer settled (`Backend.Build`); the `varve` command
settles it once.

Each service answers `CursorSecretID`, an identifier of its secret that derives no cursor key.
Every handler refuses a `Backend` whose `Service` and `Explore` answer different
identifiers: `NewLoggedHandler` panics, and `NewBoundHandler` logs the cause and answers
an internal error. The check sees one `Backend` at a time, so the replicas that serve one
record still need that record's secret, configured in each.

[A test](../../internal/storage/local_reads_test.go) fails on a new read of the server's
own disk, environment or provider clients in the server, storage, explore, listingread or
listingrun packages, outside the list of existing reads it keeps with their reasons. A
composition that builds listingread's reads or a runner inherits the reads listed for it.
Its doc comment says what it cannot see.

[A test](../../internal/server/store_imports_test.go) fails if a production file of the
server, or of a package of this module it imports directly or through others, imports
the SQLite adapter or one of the SQLite drivers the test lists. It reads no package of
another module, and it cannot see SQLite-specific behavior behind portable types. The
server's tests may still build their fixtures over SQLite. Service composes the backend
over the SQLite store.

The SQLite adapter marks a failure of the record itself, such as a busy store or a full
disk, with [apierr.RecordFailure](../../internal/apierr/record_failure.go), and the
server logs it. A read-only server keeps its answers only when the backend supplies
`RecordVersion`. `varve serve --read-only` supplies SQLite's data version.

OS operations on a local disk belong in [localfs](../../internal/localfs). Its `Folder` is a folder
held open, whose methods take one name and follow no link. A rename or removal of a folder
checks first that the name is still the folder held; `TryLock` and `Unlock` lock a file between processes. The files of drop-offs and the copies of
listings go through it. Mount tables
and APFS firmlinks live in [mounts](../../internal/mounts); how a machine's mount table is
reported, by the server for its own machine and by the CLI for the machine `VARVE_MACHINE`
names, lives in [mountreport](../../internal/mountreport). Windows handle operations
and file URI parsing have their own packages. [winhandle](../../internal/winhandle) ·
[fileuri](../../internal/fileuri)

## Reads that wait for admission

`Options.Admit` of `listingread.New` takes a `storage.Admission` that decides when the reads of a
saved listing listed below start. The reads call `AdmitRead` before they open anything, with the
read's context, run under the context it returned, and call its release once when the read is over,
however often its source is closed. A nil admission admits every read at once.

Each of these calls asks once:

- browsing: a page of contents, a key looked up, a level checked or totaled, or an inventory
  checked again;
- usage reports of a storage and of a machine, patterns and the files under a path, figures and
  groups, and metadata;
- the `Resolver`'s reads: a refresh, a first measurement and putting an inventory in use;
- a range version's capture;
- an import, a received listing (`Reads.ReadReceived`) and the folder read of a settlement;
- a runner's measure of the bytes its inventories store (`Reads.Admit`).

Live listings are not admitted: a Bucket's children, a key looked up or a level scanned live, and
a Filesystem's live patterns with the temporary listing they replay.

Four reads of a saved listing are outside `Options.Datasets`, and three of them are not admitted:

- Swath's range writer (`refresh.Prepare`) reads the version it builds on with the reader's
  default limits, since it takes none. It runs inside its capture's admission.
- Swath's move of `CURRENT` after a range version is published (`refresh.SetCurrent`, in service)
  and its removal of an inventory's versions (`refresh.PruneIn`, `refresh.ClearCurrentIn`, in
  swathlist) take no limits either. They run outside listingread's reads, and are not admitted.
- A runner's `ReachedEnd` reads only the manifest's JSON, at most 64 MiB, and takes no context to
  be admitted with.

The admission keeps these rules:

- `AdmitRead` blocks until the read may start, and then returns the context the read runs under
  (which may carry the server's limit of a read) and the release.
- On cancellation it returns the context's cause (`context.Cause`). The read then fails as with any
  end of its caller's context, which records nothing.
- An error while the context is live is an internal failure, answered with a fixed message. No
  answer carries the admission's error, so the host reports it itself.
- A read may ask while another of the same request still holds its admission. An admission that
  bounds how many run at once must not make the one wait for the other.

The read runs under the admitted context, whose deadline bounds it. A read holds its admission
only while it runs:

- Varve takes the locks a read needs, such as an inventory's versions lock, before it asks. An
  admitted read waits for no lock that a read waiting for admission may hold.
- A source the `Resolver` returns holds its admission until it is closed, and its observations run
  under their callers' contexts.
- A range version's capture holds its own until the version is prepared, and the version's figures
  are measured in it.

[admission.go](../../internal/listingread/admission.go) ·
[admission_test.go](../../internal/listingread/admission_test.go)

## Swath and read engines

Swath supplies listing, sorted listing files, rooted reads and the per-prefix disk
tally. Varve defines which roots and paths a read may serve, how to interpret missing
facts and when a result becomes visible in the record.

- [swathlist](../../internal/swathlist) manages the child lister and its workspace, copies the listing at a drop-off into a staging folder (`CopyListing`) and sweeps what stopped commits left. Varve decides which attempt owns the files and which ended listings to retain. [swathrun](../../internal/swathrun) holds the Swath report, progress and manifest evidence types shared between listing runs and the record.
- [swathsource](../../internal/swathsource) adapts live and inventory readers. [swathremote](../../internal/swathremote) opens remote listing stores. Its anonymous reader supplies unsigned clients to Swath’s pinned object readers for first measurements from remote inventories.
- [usage](../../internal/usage) builds storage and machine reports, and counts a Bucket listing into stored totals. [pathshape](https://github.com/varveio/pathshape) discovers path patterns, and [stored_patterns.go](../../internal/storage/stored_patterns.go) encodes stored Bucket summaries. [objprice](../../internal/objprice) prices measured Bucket objects.

## Test support

Test helpers live beside the packages they exercise: [testrecord](../../internal/testrecord) tests the store contract over store interfaces, [teststorage](../../internal/teststorage) composes storage services for tests, [responsecheck](../../internal/responsecheck) checks HTTP responses against the OpenAPI contract, [testobjectstore](../../internal/testobjectstore) serves an in-process S3 bucket, [testdocker](../../internal/testdocker) checks Docker support for integration tests, [testtemp](../../internal/testtemp) handles temporary folders across operating systems, and [testwalk](../../internal/testwalk) supplies an in-memory walk that holds callers to the walk contract.

## Import rules

[archtest](../../internal/archtest) (`go test ./internal/archtest`) enforces the repository's package boundaries across all non-test Go files under `internal/`:

| Rule | Scope | Constraint |
|---|---|---|
| Domain isolation | `internal/storage` | Imports none of `sqlite`, `service`, `compose`, `server`, `explore`, `listingread`, `cli`, `dropoff`, or `listingrun`. |
| SQLite confinement | `internal/` outside `internal/sqlite` | Never imports SQLite drivers (`go-sqlite3`, `modernc.org/sqlite`) or generated query packages (`sqlcgen`, `childsqlc`). |
| SeekParquet allowlist | `internal/` | Only `listingread`, `listingrun`, `swathremote`, and `swathtest` may import `github.com/varveio/seekparquet/go`. |
| Named interfaces | `internal/` | No inline anonymous-interface type assertions (`.(interface{...})`). |
| Package map | `internal/*` | Every top-level package under `internal/` is documented on this page. |

The [acceptance suite](../../acceptance/README.md) exercises the assembled application
through the built binary.
