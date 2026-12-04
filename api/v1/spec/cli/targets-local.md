# Local paths and symbolic links

Forms 2 and 3 name a path on the machine running the CLI. See [Choose the target form](targets-forms.md#choose-the-target-form).

## Resolve a local path

1. Join a relative path to the working directory as the system resolves it (`pwd -P`).
2. For an operand subject to the [write check](#check-a-typed-path-before-a-write), inspect the typed components before removing `..`.
3. Remove `.`, `..`, empty components and a trailing separator as text. Follow no symbolic link in the typed path.
4. Apply [the path map](the-path-map.md#the-path-map).
5. Through an endpoint, apply [server placement](targets-scope.md#place-an-unmapped-local-path-through-a-server) if no map entry fits. This decides the target.
6. Otherwise, for a resulting absolute machine path, use the record's own machine unless the map names another. For `find` and `search --in`, apply the [machine scope rules](targets-scope.md#search-under-a-machine-path). For other commands, *Placing a machine's path* in [`FilesystemSettings`](../api/schemas/FilesystemSettings.md) gives the Filesystem and the path inside it.

If ordinary machine-path placement in step 6 finds no recorded Filesystem holding the path, it fails with `STORAGE_NOT_FOUND` and the next step `varve storage add`. On a new record with no Filesystem, this applies to every path requiring that placement.

The CLI inspects links in the typed path only for the write check below. The operation that registers a path [refuses a symbolic link](../api/registerPath.md#registerpath-rules) (`registerPath`).

## Check a typed path before a write

A command that writes to the record or disk checks only the operands and forms below.

| Operand | Forms subject to the check |
|---|---|
| TARGET of `register`, `edit`, `tag`, `untag`, `unregister` and `refresh` | A path on this machine. URIs and `HEAD:REST` are exempt. |
| SRC and DST of `relink` | A path on this machine, for each operand. URIs and `HEAD:REST` are exempt. |
| PATH (the operand of `storage add`, and `--path`) and LOCATION | Each operand's [own rule](targets-operands.md#read-a-path-or-import-location) must read it as a path. The check excludes URIs. Neither operand has a `HEAD:REST` form. |

For a word read as a local path, read-only commands (`show`, `ls`, `paths`, `du`, `summary`, `find`, `search --in`) take the word as text without inspecting links.

For PATH or LOCATION read as a path and sent to another machine's server, the CLI still inspects components on this machine. It sees none of the other machine's links.

For the listed operands read as paths, check whether a `..` follows a possible link.

1. Inspect the typed components from left to right where each stands on this machine. Follow none.
2. Stop at the first symbolic link or component the CLI cannot inspect. Never look behind it. On Windows a junction counts as a symbolic link.
3. Refuse the word if any `..` follows that component, whether the `..` removes that component or one typed after it. With no later `..`, this rule allows the word.

The CLI treats a component as uninspectable when inspection fails without establishing its absence, for example because the system denies permission. Such a component might be a link.

A missing component is no link. The write check never refuses the word for that component. A `..` leaving the physically resolved working directory has no preceding link there.

Removing `..` as text can give a different folder from going up after a link. If `hop` links to `actual/deep`, lexical cleanup gives `pick` for `hop/../pick`. The system would resolve it to `actual/pick`.
If `outer` is a link, the write check refuses `outer/inner/../pick` just as it refuses `hop/../pick`. Both have a `..` after the link.

## Report the component that prevented the write

The CLI returns [`INVALID_PATH`](../../cli/errors/INVALID_PATH.yaml) with reason `dotdot_across_link` and exits 1, as for other path refusals the CLI makes.
It calls no command operation and writes nothing.

The refusal names the component and the path that lexical cleanup gives. For a symbolic link, it identifies the component as a symbolic link.
For a component it could not inspect, the CLI reports the system's reason without calling the component a link.

The step asks for the intended folder. Varve does not follow the link to choose one. The CLI contract's `errors` entry for this refusal gives the sentences and steps.
