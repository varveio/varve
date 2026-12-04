# Contract authoring tool

Edit the trees under `api/v1/cli/` and `api/v1/openapi/`. Run `make generate`
from the repository root and commit the fragments and generated outputs.
The machine-readable CLI and OpenAPI bundles stay at `api/v1/cli.yaml` and `api/v1/openapi.yaml`.
Each bundle starts with a generated comment that names its source directory
and the command to rebuild it.
For a merge conflict in a bundle, resolve the fragments and provider inputs,
run `make generate`, then stage the regenerated bundle.

`cli/index.yaml` orders the sections, commands, topics and error codes.
Each list item retains its indentation. In command flags, `{use_flag: force}`
names a shared flag. A block mapping with `use_flag: force` and additional
fields overrides it. Bundling restores YAML aliases and merges. Anchor names
must be unique within each bundle.

`openapi/root.yaml` lists paths and components in bundle order. Each path and
handwritten schema has its own file. Each provider schema region has a mapping
in `components/schemas/`. Edit `api/v1/providers/` for those schemas and the
marked CLI and API regions. Schema references there are relative to
`openapi/components/schemas/`.

`components/parameters.yaml` and `components/responses.yaml` each map component
names to definitions. OpenAPI 3.0 supports an external reference on each named
component. The root uses one-line references such as
`StorageParam: {$ref: components/parameters.yaml#/StorageParam}`. References
resolve from the containing file. In grouped mappings, comments before the
first member are file headers and stay in the source. This includes the
providergen header. Comments between members and after the last member follow
the preceding definition into the bundle.

The splitter names files in `components/examples/` for the path or component
that references each example. Collection and item routes share a family for
paths, storage, machines and cloud accounts. Inventory creation, import and
lifecycle operations share `inventories.yaml`. Other routes use the path
filename. The shared error response owns `Error.yaml`. An example referenced
by several families takes the lexically first filename. Examples linked by
YAML aliases stay together under the family of their first referenced
declaration in bundle order. Examples without a referring family go in
`unreferenced.yaml`. Each family preserves declaration order.

## Check and compare

`make generate-check` checks provider output and compares the bundles with
their trees before regenerating. To compare the trees with an older revision,
run `go run ./internal/contracttool compare --base REV`. It reports byte
identity, identifies an older bundle that differs only by its generated header,
or compares ordered, typed YAML with aliases and merges expanded.

Splitting a headed bundle drops its generated first line from the index.
Bundling restores that line and preserves the index's own comments.
To split both contracts into a fresh directory and inspect their bundles:

```sh
trial=$(mktemp -d)
go run ./internal/contracttool split --rev HEAD --out "$trial"
go run ./internal/contracttool bundle --tree "$trial" --out "$trial/bundles"
```

## Port a pull request that edits the bundles

Start on a clean branch based on `main`. Set `PR_TIP` to the pull
request's tip commit. From the repository root run:

```sh
internal/contracttool/rebase.sh "$PR_TIP"
make generate
```

The script splits the merge base and the PR tip, then applies their fragment
diff with `git apply --3way`. Resolve and stage any fragment conflicts before
regenerating. Carry over the PR's other handwritten changes (including
provider descriptions) separately, then review and commit the generated
outputs before running `make generate-check`.
