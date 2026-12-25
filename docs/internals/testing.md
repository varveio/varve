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
The rules a store of the record keeps are tested once, in
[internal/testrecord](../../internal/testrecord), through the interfaces the
domain and the server read the record by; the SQLite store runs that suite
from its own tests, as any other store would. A store that keeps part of the
contract names what it lacks from the suite's list
([Lack](../../internal/testrecord/lack.go)): the suite skips the rules that
need it and reports them, and a store fails for what it lacks and does not
name.
The suite's [core](../../internal/testrecord/core.go), every rule but the
three a lack skips whole, runs whatever a store declares. An unfiltered run
of the rules that apply on the platform fails when a lack would skip one of
them, or when one does not run. That guarantee does not reach a filtered run:
a rule that `-run` or `-skip` leaves out is excused, and skipping a nested
case changes neither the count of rules run nor the names skipped, so counts
and skip lists cannot certify that a filtered run is complete. A store's
conformance CI must run the suite unfiltered, nested cases included.
A store that declares anything also compares the names of the skipped rules
that `Run` returns, the whole sorted list and not its length, with a literal
list checked in beside its test, in that unfiltered run. A change of that
list is reviewed with its reason.
The public CI also runs Go checks on macOS and Windows and acceptance tests on macOS.
See [Windows arm64 lacks a native CI run](../guide/known-limits.md#windows-arm64-lacks-a-native-ci-run).

## Before you write a test

Read this before adding, changing or deleting a test. The rules apply to
the tests a change adds or touches; older tests are brought in line when
their package is next consolidated.

## Where a behavior is tested

Each contract has one primary owner, and its cases live there.

| Layer | Owns | Its tests do not |
|---|---|---|
| `usage` | Aggregation and its limits | Read a record or a listing |
| `storage` | Lifecycle and totals invariants | Check SQL details |
| `sqlite` | Constraints, triggers, queries and upgrades | Check domain rules again |
| `service` | Wiring, publication, cancellation and races | Redo the arithmetic of `usage` or the rules of `storage` |
| `server` | HTTP mapping: routes, parameters, statuses, wire fields | Check domain rules again |
| `cli` | Parsing, request building and rendering | Open a record |
| `acceptance` | What a user sees: flows, output and exit codes | Walk every edge case of a rule |

A test at another layer is kept only when it catches a different failure,
and it says which: a wiring fault, a race, a mapping.

A package outside the table owns the behavior it exports. Its cases live
in its own tests, and its callers test only how they use it.

## Write a test

1. **It fails for the reason it names.** Break the behavior on purpose, see
   the test fail, and put the fault and the failing line in the pull request.
2. **Its expected values are exact and independent.** Write them as literals
   or take them from the contract or a simple model. Assert the exact set and
   count where the contract defines them.
3. **It asserts through exported identifiers.** A test that names an
   unexported one says which invariant it holds and why the exported
   boundary cannot reach it.
4. **A fix is a row before it is a function.** Extend the table for that
   contract. Add a separate test only when its setup, action or assertion
   differs, and say how.
5. **It uses the package's fixture builder.** Extend the builder before
   adding another for the same fixture.
6. **It builds the order of events.** Use barriers and injected clocks. Poll
   only at a real process boundary.
7. **A negative test is specific.** It asserts the error the contract names
   and what the record holds afterwards. An upgrade test starts from a
   populated older record.
8. **Production code takes its clock and its store as dependencies.** It has
   no branch, method or flag that exists only for a test.

## Do not write

- An expected value computed by calling the function under test, or by a
  copy of its code.
- An assignment that overwrites a field of the result before comparing it.
- `at least N`, or a substring match, where the contract defines the exact
  set or the exact output.
- A second fixture builder or fake server for a fixture the package already
  builds.
- A record on disk to test what the CLI parses, sorts or prints.
- Thousands of objects to check a default.
- `time.Sleep` to order events.
- A file or a test named after a fix, a finding or a review round. Name it
  after the behavior.

## Change or delete a test

Tests are deleted and merged as the design moves: when a table lands, the
tests it covers go in the same change, and when a design is replaced, its
tests go with it.

For each assertion a change removes or weakens, the pull request names the
test and the case that still covers it, or the requirement that no longer
holds. A passing suite is not that evidence. Where a package has a list of
injected faults, the tests must catch as many of them after the change as
before.

Someone other than the author reads new tests and deletions for three
things: the owner layer, whether the test survives a refactor, and whether
it would catch a plausible bug.

For how parallel listing behaves on large buckets, see the
[Swath field guide](https://swath.varve.io/field-guide/) and
[What a listing costs](../concepts/inventories.md#what-a-listing-costs).
