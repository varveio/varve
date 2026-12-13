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

For how parallel listing behaves on large buckets, see the
[Swath field guide](https://swath.varve.io/field-guide/) and
[What a listing costs](../concepts/inventories.md#what-a-listing-costs).
