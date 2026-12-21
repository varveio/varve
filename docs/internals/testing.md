# How Varve is tested

Three kinds of check stand behind a release:

- **Go tests.** `go test ./...` runs each package's tests. Integration
  tests against LocalStack and fake-gcs-server run in Docker and are
  skipped when Docker is missing; [CONTRIBUTING.md](../../CONTRIBUTING.md#test)
  shows how to run them without skipping.
- **The acceptance suite.** [acceptance/](../../acceptance/README.md) runs the
  built binary as a user would and checks only what it prints, its exit
  status and what it leaves on disk. It is its own Go module and imports
  nothing from Varve, so a scenario cannot call an internal function. Each
  scenario states one behavior, written for a person to read. A change to a
  scenario needs the owner's approval.
- **The documentation's examples.** `TestExamples`
  ([docs/examples_test.go](../examples_test.go)) runs the marked CLI examples in
  the README, guide and concepts against the built binary in private records.
  The comparison allows IDs, times and column widths to vary. A provider
  read marked `real-run` runs against a bucket stand-in. The comparison preserves literal cells, row order and row count.

Before a change merges, it has to pass `gofmt`, `go vet` (also for
Windows), the Go tests, race-detector runs of the packages that walk
listings and count them, and the acceptance suite. These run on Linux. On
main the race detector runs the whole suite. Tests of a caller of a walk
use `internal/testwalk`, which hands batches over in any order the walk
contract permits and overwrites each once emit returns.
The public CI also runs Go checks on macOS and Windows and acceptance tests on macOS.
See [Windows arm64 lacks a native CI run](../guide/known-limits.md#windows-arm64-lacks-a-native-ci-run).

## Where a behavior is tested

Each behavior has one owner layer and is tested there once.

| Layer | Owns |
|---|---|
| `usage` | Aggregation and its limits |
| `storage` | Lifecycle and totals invariants |
| `sqlite` | Constraints, triggers, queries and upgrades |
| `service` | Wiring, publication, cancellation and races, not arithmetic again |
| `server` | HTTP mapping |
| `cli` | Parsing, request building and rendering, never a real record |
| `acceptance` | What a user sees: flows, output and exit codes |

A Go test repeats what a scenario owns only to isolate a fault or a race that
acceptance cannot reach.

## Write a test

A test is kept as long as the code it tests, so write the one that earns its
place.

1. **It can fail.** Name the behavior the test holds in place, and see it fail
   when that behavior breaks before you commit it.
2. **Its expected values are independent.** Take them from the contract, from
   the inputs or from a simple model, never from the function under test.
3. **It asserts through the exported boundary.** Name an unexported function
   only where its comment states a contract.
4. **A fix extends a table.** Three or more variants of one flow are one table.
   Arithmetic and state-machine invariants get a seeded property test against
   a naive oracle.
5. **It replaces what it covers.** When a table or an invariant lands, delete
   the tests it covers in the same change. When a design is replaced, its
   tests go with it.
6. **It uses the package's fixture builder.** Do not add a second record
   builder or fake server.
7. **It builds the order of events.** Use barriers and injected clocks, not
   sleeps. Poll only at a real process boundary.
8. **A negative test is specific.** It asserts the error and that stored state
   is unchanged. An upgrade test starts from a populated older record.
9. **Production code has no hook for it.**

## Review a test

Someone other than the author reads new tests for three things: the owner
layer, whether the test survives a refactor, and whether it would catch a
plausible bug. Deleting or weakening a test needs the same second read, and
the pull request says what still covers the behavior.

For how parallel listing behaves on large buckets, see the
[Swath field guide](https://swath.varve.io/field-guide/) and
[What a listing costs](../concepts/inventories.md#what-a-listing-costs).
