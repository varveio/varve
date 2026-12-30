# Varve agent guide

Read this guide and [CONTRIBUTING.md](CONTRIBUTING.md) before changing Varve.

## Authority

1. This guide governs work in the repository.
2. The contracts in `api/v1/` define product behavior. The [CLI sources](api/v1/cli/)
   define commands, flags and output. The [HTTP sources](api/v1/openapi/) define
   operations, wire shapes and errors. The HTTP contract owns operation
   semantics. The prose under `api/v1/spec/` is part of both contracts;
   [api/v1/spec/README.md](api/v1/spec/README.md) lists it.
3. `docs/` explains the contracts. The user guide lives in `docs/guide/`, concepts live in `docs/concepts/`,
   the generated reference starts at `docs/reference/README.md`, and
   `docs/glossary.md` defines terms. `docs/internals/` explains the
   implementation and never overrides the contracts.

Edit `api/v1/cli/` and `api/v1/openapi/`. The flags of a Bucket's options, between
`# options:begin` and `# options:end`, come from Swath's protocols through
`internal/storage`. Run `make generate` to rebuild them and the committed
machine-readable bundles. For a
bundle conflict, resolve the fragments and regenerate. See CONTRIBUTING.md
for porting contract edits from a pull request that changed the bundles directly.

If formal documents disagree, surface the contradiction and follow the
authority order. Correct the lower-authority document when the change is in scope.

## Read what the task needs

Start with [docs/README.md](docs/README.md).

| Task | Read |
|---|---|
| Writing or editing a page of `docs/` | `docs/style.md`: page kinds, word limits, when to split, sentence rules |
| Product scope or user behavior | `docs/guide/README.md` and the relevant guide page |
| CLI command, flag or output | `api/v1/cli/`, its rules in `api/v1/spec/cli/`, `docs/guide/use-output-in-scripts.md` |
| HTTP operation, wire shape or error | `api/v1/openapi/`, its rules in `api/v1/spec/api/` |
| Entities, persistence or IDs | OpenAPI schemas, `internal/sqlite/migrations/`, `docs/glossary.md` |
| Implementation | [Contributor index](docs/internals/README.md) and [package map](docs/internals/packages.md) |
| Local path walking or aggregation | `docs/concepts/targets.md`, `docs/guide/known-limits.md` |
| Browser UI | `docs/concepts/server.md` |
| Build, generation or release | `CONTRIBUTING.md`, `RELEASING.md` |
| Writing, changing or deleting a test | `docs/internals/testing.md`: the owner layer of each behavior, and the rules for a test |
| Acceptance, or writing a scenario | `acceptance/README.md`: a scenario is one behavior, written for a person to read (*Add a scenario*) |

## Product floor

- Filesystems and Buckets are storage. A machine owns its Filesystems.
  A registered path belongs to one storage and is identified by that storage
  and its path. Machines and cloud accounts have no registered paths of
  their own. Use `Machine`, `Path`, `Observation` and `refreshPath` in the
  HTTP contract for the details.
- Each CLI command calls one typed operation through the local or HTTP
  client, with the exceptions in the CLI contract. Keep the entry point
  and Cobra parsing thin. The CLI never accesses SQLite directly.
- Users register paths manually. The HTTP contract covers Varve's own
  registrations, and the automatic registration of a Bucket's folders
  by object count and above manual registrations (`analyzeInventory` with
  `register_min_objects` and `register_parents`), which exists so that those
  folders have stored totals and carries no meaning.
  Keep other discovery and templates out of scope.
- The record owns the inventory lifecycle. V1 excludes derived trees,
  event logs, observation history and Task or Execution entities. Keep
  tag materialization, cleanup, destructive storage commands, a daemon,
  MCP, watchers, hosted sync and stable moved-path identity out of scope
  unless maintainers agree to extend it.

## Public stability and open decisions

Varve is at 0.x. We try not to break existing commands, flags, fields
and output, but anything may change in a minor release, and the release
notes name what changed. A patch release fixes bugs and keeps them as
they are. The stability sections of both contracts state this rule and
which additions a client must tolerate. Do not mark any part of either
contract experimental.

- The CLI rule covers command names and operands, flags, exit codes,
  JSON and TSV output, JSON errors, target forms and environment
  variables, subject to the contract's exceptions. Human-readable text
  must match this release's contract and may change in a patch. Hidden
  commands are outside the rule.
- The HTTP rule covers routes and methods, operation IDs, parameter and
  field names, types and meanings, required request fields, response
  non-null guarantees, enum meanings, error codes, statuses and
  documented details, and the contract's shared rules. Error message
  wording, object member order, cursor contents and generator
  annotations are outside the rule.
- The public ID codes are frozen as `fs_`, `bk_`, `ca_`, `mch_` and
  `inv_`. Use `register` and `registered path`. A row means the path is
  registered, and writing direct metadata implies registration.
  `unregister` removes the row.
- Ownership and presentation of nested registered paths in grouped totals
  remain open. Follow the current `PathGroup` contract.

## Development posture

Build the smallest complete change. Add behavior, abstractions or tests
when a current requirement needs them, a real failure calls for them, or
they simplify the system. Guard against silent wrong results, record
corruption, root escape, data exposure and unintended writes. Prefer the
standard library and existing code. Agree on new dependencies with a
maintainer before adding them. Explain why existing alternatives fall short.

Check the working tree, read the relevant contracts and source, and state
the intended outcome, how to verify it and what is out of scope. Keep
adjacent cleanup and deferred features out of the change.

## Go and SQL

- Follow standard Go idiom and format with `gofmt`. Use domain names and
  conventional initialisms. Put `context.Context` first at blocking and I/O
  boundaries. Return errors for input and operational failures, and use
  `errors.Is` or `errors.As` when inspecting causes.
- Document exported handwritten identifiers and each handwritten package.
  Explain caller-visible behavior, invariants and failure consequences.
- Leave a blank line between top-level declarations and between distinct
  phases of a longer function. In multiline SQL, put each column,
  constraint, assignment or selected expression on its own line. Leave a
  blank line between statements and after migration directives.
- Keep SQL in the SQLite adapter. Write queries in
  `internal/sqlite/queries/*.sql` and regenerate with `make generate` after
  changing SQL inputs. sqlc reads `internal/sqlite/schema.gen.sql`, which
  that command writes from the migrations. For SQL that sqlc cannot express,
  document why it is inline. Change generated code through its inputs.
- For each future schema change, add one numbered SQL migration in
  `internal/sqlite/migrations/`. Follow the five-digit prefix used in
  `internal/sqlite/migrations/00001_schema.sql`, which never changes once
  released. Name every `CHECK` constraint. Write each migration to upgrade
  an existing record in place, in one transaction, and safe to apply again;
  an open that is not read-only applies it. A table is rebuilt by the recipe
  in [record internals](docs/internals/record.md).

## Structural maintainability

Keep concrete packages cohesive. Split files before introducing a package
unless there is a real ownership or dependency boundary. Define small
interfaces where a caller needs substitution. Keep mutable state together by
owner and lifetime. Use signatures that show what is required and group
parameters only when they form one concept.

Use named types and constants for lifecycle states at their point of
ownership. Keep transaction and filesystem handles inside their adapters.
Make validation, persistence, publication and cleanup phases clear.
Separate mechanical file moves from semantic changes. Preserve error
identity, cancellation, cleanup and publication order, and machine output.

## Package boundaries

- Store-independent domain and lifecycle rules have one owner
  (`internal/storage`, `internal/pathcond`, `internal/storagepath`,
  `internal/usage`). `internal/sqlite` holds SQL, row mapping, and
  transactions — call domain decisions from the adapter rather than
  implementing them inside it.
- Declare required or optional store and support capabilities as named
  interfaces and assert them at compile time in the adapter; never probe
  with anonymous interfaces or reach into another service's private fields.
- Never copy an unexported helper across packages; export it from its
  owner or move it where both callers can import it.
- `go test ./internal/archtest` enforces the import and boundary rules
  documented in `docs/internals/packages.md`; do not broaden an allowlist
  merely to make a change pass.
- Document only this repository's behavior and its public dependencies.

## Verification and contributions

- Run the smallest check that can catch the change, then the appropriate
  broader checks in [CONTRIBUTING.md](CONTRIBUTING.md). For documentation,
  check links, examples and consistency, and run `git diff --check`.
- Test SQL and schema changes with a fresh record, and test the upgrade
  path for a new migration. For containment, symlink handling, transactional
  publication or concurrency ordering, add a focused test and seek an
  independent review. Use a barrier to establish a required interleaving.
- Before adding, changing or deleting a test, read
  [How Varve is tested](docs/internals/testing.md#before-you-write-a-test).
- Test a behavior at the layer that owns it. A test at another layer says
  which different failure it catches.
- Add a fix as a row of an existing table, with exact expected values that
  do not come from the code under test. Reuse the package's fixture builder.
  Show that the test fails without the fix and passes with it.
- For each assertion you remove or weaken, name in the pull request the test
  that still covers it, or the requirement that no longer holds.
- Use race, stress and platform checks when the risk or release calls
  for them.
- Review the handwritten diff after formatting. Check for missing behavior
  and for changes that can be dropped. Report what ran and what did not.
- Changes to `api/v1/` and `acceptance/` need a maintainer's approval.
  This includes changes to what acceptance runs or counts as passing.
  List affected scenarios and why in the pull request. Fix a failing
  scenario by restoring the contracted behavior or getting approval for
  the intended change.

## Filesystem and data safety

- Never choose a storage root by default. Use component-aware rooted access. Do not follow selected symlinks. Stop at different-device nested
  mounts by default. Retain the verified boundary row; exclude it from
  this Filesystem's figures. See the same-device bind-mount limit in the guide.
- Do not implicitly read file contents, hash files or write markers.
- A Filesystem refresh counts a hard-linked file once per registered path,
  by device and inode. Exclude an entry that cannot be identified or sized
  and mark coverage as truncated.
- Treat prefix paths, tags and storage errors as untrusted output. A path
  refresh records observations without persisting names it walks or object
  keys it lists. Inventory listings follow the inventory contract.

## Repository hygiene

Write American English everywhere: prose, comments, identifiers, messages
and contract values (`color`, `behavior`, `labeled`, `summarize`).
`go test ./docs` fails on the British spellings it knows.

Preserve unrelated changes. Stage and commit only your own files by
explicit path. Keep local data, credentials, real user paths, screenshots
and build output out of Git. Do not add co-author lines. Use Git for history
and keep formal documentation focused on current behavior and material rules.
