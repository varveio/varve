# Contributing

Thank you for helping with Varve. Use the [contributor index](docs/internals/README.md) to find the code and tests for the part you are changing.

## Build

Use Go 1.27.5 or newer in the 1.27 line. With automatic toolchain selection,
an older Go installation may need network access to download Go 1.27.5.
Release builds and `make build` set `CGO_ENABLED=0`. For the browser UI, use Node 24.19.0 and npm 11.17.0 as specified in `ui/package.json`.
Git obtains the checkout and supplies the version's commit and date.
Without Git metadata, `varve version` reports `unknown` for the commit and uses the executable's modification time for the date.

`go install github.com/varveio/varve/cmd/varve@latest` reports the Go module
version (a pseudo-version for an untagged revision) and `commit: unknown`.
A plain `go install` can enable cgo by default for a native build.
Set `CGO_ENABLED=0` for a CGO-free install.
Use a release archive or `make build` for the embedded browser UI and commit stamp.

On Linux or macOS, build the CLI with the browser UI and check its version:

```bash
git clone https://github.com/varveio/varve
cd varve
make build
export PATH="$PWD/bin:$PATH"
varve --version
```

Without Make on Linux or macOS, run these commands from the source checkout:

```bash
npm ci --prefix ui
npm run build --prefix ui
version=$(git describe --tags --match 'v*' --exact-match HEAD 2>/dev/null || echo 0.4.0-dev)
CGO_ENABLED=0 go build -tags embedui -trimpath \
  -ldflags "-s -w -X main.version=$version -X main.commit=$(git rev-parse --short HEAD) -X main.buildDate=$(git log -1 --format=%cI)" \
  -o bin/varve ./cmd/varve
./bin/varve version
```

On Windows, open PowerShell in the source checkout. To build the CLI and API:

```powershell
$env:CGO_ENABLED = '0'
go build -trimpath -o varve.exe ./cmd/varve
.\varve.exe --version
```

To include the browser UI, use the pinned Node and npm versions in the same checkout:

```powershell
npm ci --prefix ui
npm run build --prefix ui
go build -tags embedui -trimpath -o varve.exe ./cmd/varve
```

Put `varve.exe` in a folder on your user PATH to run it from another folder.

## Test

Run these before you send a change:

```bash
make fmt-check        # gofmt
go vet ./...
go test ./...
```

Integration tests against LocalStack and fake-gcs-server run in Docker through
Testcontainers and are skipped when no Docker is available.
`make test-localstack` and `make test-fake-gcs` run them and fail instead of
skipping.

The acceptance suite in `acceptance/` runs the built binary as a user would.
How to run it, and how to write a scenario, is in
[acceptance/README.md](acceptance/README.md).

For a change to the browser UI, also run:

```bash
npm ci --prefix ui
npm run verify --prefix ui   # type check and UI tests
make ui-check                # rebuild the bundle and test the embedded UI
```

### Write a test

A test is kept as long as the code it tests, so write the one that earns its place.

1. Name the behavior the test holds in place, and see it fail when that behavior breaks before you commit it.
2. Test a behavior at the layer that owns it, once:

   | Layer | Owns |
   |---|---|
   | `usage` | Aggregation and its limits |
   | `storage` | Lifecycle and totals invariants |
   | `sqlite` | Constraints, triggers, queries and upgrades |
   | `service` | Wiring, publication, cancellation and races, not arithmetic again |
   | `server` | HTTP mapping |
   | `cli` | Parsing, request building and rendering, never a real record |
   | `acceptance` | What a user sees: flows, output and exit codes |

3. Do not repeat in Go what a scenario already owns, unless the Go test isolates a fault or a race that acceptance cannot reach.
4. Take expected values from the contract, from the inputs or from an independent model, never from the function under test.
5. Assert through the package's exported boundary. Name an unexported function only where its comment states a contract.
6. A fix extends a table or a property. Three or more variants of one flow are one table. Arithmetic and state-machine invariants get a seeded property test against a naive oracle.
7. When a table or an invariant lands, delete the tests it covers in the same change. When a design is replaced, its tests go with it.
8. Use the package's fixture builder. Do not add a second record builder or fake server.
9. Order events with barriers and injected clocks, not sleeps. Poll only at a real process boundary.
10. A negative test asserts the specific error and that stored state is unchanged. An upgrade test starts from a populated older record.
11. Add no hook to production code for a test.
12. Have someone other than the author read new tests for three things: the owner layer, whether the test survives a refactor, and whether it would catch a plausible bug. Deleting tests needs the same second read.

## Generated code

For files marked `// Code generated ... DO NOT EDIT.`, edit their source and regenerate.

Edit the contract fragments in [`api/v1/cli/`](api/v1/cli/) and [`api/v1/openapi/`](api/v1/openapi/).
OpenAPI parameters share `components/parameters.yaml`. Examples are grouped
by resource family under `components/examples/`. The
[contract tool guide](internal/contracttool/README.md) explains how to place them.
Provider regions come from `api/v1/providers/`. Run `make generate` to
rebuild the machine-readable bundles (`api/v1/cli.yaml` and `api/v1/openapi.yaml`),
Go and UI types, help and reference pages, and queries from `internal/sqlite/queries/`.
The committed bundles are marked generated in `.gitattributes`. To regenerate only the
UI types from the current bundles, run `npm run generate:api:v1 --prefix ui`.

For a bundle conflict, resolve the source fragments, run `make generate`
and stage the bundle. To port a pull request that edits the bundles directly,
start on a clean branch based on `main`. Set `PR_TIP` to the pull request's
tip commit and run `internal/contracttool/rebase.sh "$PR_TIP"`. Carry over
the other handwritten edits and regenerate.

## Sending a change

- Report a security vulnerability privately, as [SECURITY.md](SECURITY.md)
  says, never in a public issue or pull request.
- For anything larger than a small fix, open an issue first so the change can be
  agreed before you write it.
- Open a pull request against `main` with one purpose: one behavior or one
  focused correction.
- Add the smallest test that would catch a regression in the changed behavior,
  as [*Write a test*](#write-a-test) says.
- Format Go with `gofmt` and follow standard Go idiom.
- Do not add a dependency without agreeing it in the issue first.
- Do not commit local databases, inventories or listings, credentials, real
  user paths, screenshots, or build output.

## Sign your commits

Varve accepts contributions under the [Developer Certificate of Origin](https://developercertificate.org/).
Add a `Signed-off-by` line to every commit. It certifies that you wrote the
change, or otherwise have the right to submit it under the project's license.

```text
Signed-off-by: Your Name <your.email@example.com>
```

Git adds the line when you commit with `-s`:

```bash
git commit -s -m "Describe the change"
```

The sign-off must match the commit's author.

## License

Varve is licensed under the [Apache License 2.0](LICENSE). As section 5 of that
license says, a contribution you intentionally submit for inclusion is under
the same license, without additional terms or conditions.
