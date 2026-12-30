# The contracts in prose

These files are written by hand. Nothing generates them: edit them here,
as [STYLE.md](STYLE.md) says. They are part of the contracts and a
protected path like the rest of `api/v1/`. Edit structured contract data under [`api/v1/cli/`](../cli/) and
[`api/v1/openapi/`](../openapi/). The
options of a Bucket and their flags come from Swath's protocols, through [`internal/storage`](../../../internal/storage/).
Run `make generate` for the two machine-readable YAML bundles and the pages
under `docs/reference/`.

The rules of the contracts in prose, by section. They are part of the
contracts, beside the data they describe. The [Targets](cli/targets.md), [Output](cli/output.md),
[`varve patterns`](cli/commands/patterns.md) and [`refreshPath`](api/refreshPath.md)
entry pages list their parts in reading order. Contributors use the
[spec writing guide](STYLE.md) when revising these rules.

## Shared by both contracts

- [Sizes, durations and times as typed](quantities.md), with [the table of cases](quantities.golden.json) every implementation is tested against

## Command line

`varve` is a client of the [HTTP operations](../openapi/paths/). Without an endpoint it opens the local record and acts as its own server.
With an endpoint (`--endpoint`, `VARVE_ENDPOINT`), it sends the same requests over HTTP, a query of paths in its GET form where it has one ([One command, one operation](cli/one-command-one-operation.md)). Commands behave the same in both modes.

The [CLI contract](../cli/) names sections of the contract in italics, such as (*Targets*).
Each shared section has an entry file in `spec/cli/`. Individual command rules live in `spec/cli/commands/`.

- [One command, one operation](cli/one-command-one-operation.md)
- [The inventory first, and live by name](cli/the-inventory-first-and-live-by-name.md)
- [Targets](cli/targets.md)
- [The path map](cli/the-path-map.md)
- [Output](cli/output.md)
- [Waiting for a listing](cli/waiting-for-a-listing.md)
- [Sending a listing to the server](cli/sending-a-listing.md)
- [Errors](cli/errors.md)
- [Help](cli/help.md)
- [Stability](cli/stability.md)
- [Words and letters kept for later](cli/words-and-letters-kept-for-later.md)
- [Files and the environment](cli/files-and-the-environment.md)

### Commands

- [`varve status`](cli/commands/status.md)
- [`varve version`](cli/commands/version.md)
- [`varve ls`](cli/commands/ls.md)
- [`varve paths`](cli/commands/paths.md)
- [`varve show`](cli/commands/show.md)
- [`varve find`](cli/commands/find.md)
- [`varve search`](cli/commands/search.md)
- [`varve du`](cli/commands/du.md)
- [`varve patterns`](cli/commands/patterns.md)
- [`varve register`](cli/commands/register.md)
- [`varve edit`](cli/commands/edit.md)
- [`varve tag`](cli/commands/tag.md)
- [`varve untag`](cli/commands/untag.md)
- [`varve unregister`](cli/commands/unregister.md)
- [`varve relink`](cli/commands/relink.md)
- [`varve refresh`](cli/commands/refresh.md)
- [`varve storage add`](cli/commands/storage-add.md)
- [`varve storage list`](cli/commands/storage-list.md)
- [`varve storage show`](cli/commands/storage-show.md)
- [`varve storage check`](cli/commands/storage-check.md)
- [`varve storage edit`](cli/commands/storage-edit.md)
- [`varve storage remove`](cli/commands/storage-remove.md)
- [`varve machine list`](cli/commands/machine-list.md)
- [`varve machine add`](cli/commands/machine-add.md)
- [`varve machine show`](cli/commands/machine-show.md)
- [`varve machine edit`](cli/commands/machine-edit.md)
- [`varve machine mounts`](cli/commands/machine-mounts.md)
- [`varve machine refresh`](cli/commands/machine-refresh.md)
- [`varve machine check`](cli/commands/machine-check.md)
- [`varve cloud-account list`](cli/commands/cloud-account-list.md)
- [`varve cloud-account add`](cli/commands/cloud-account-add.md)
- [`varve cloud-account edit`](cli/commands/cloud-account-edit.md)
- [`varve cloud-account remove`](cli/commands/cloud-account-remove.md)
- [`varve inventory create`](cli/commands/inventory-create.md)
- [`varve inventory import`](cli/commands/inventory-import.md)
- [`varve inventory list`](cli/commands/inventory-list.md)
- [`varve inventory show`](cli/commands/inventory-show.md)
- [`varve inventory use`](cli/commands/inventory-use.md)
- [`varve inventory cancel`](cli/commands/inventory-cancel.md)
- [`varve inventory resume`](cli/commands/inventory-resume.md)
- [`varve serve`](cli/commands/serve.md)
- [`varve ui`](cli/commands/ui.md)

## HTTP API

The rules of the [HTTP contract](../openapi/): [the rules that hold
everywhere, and each operation's and schema's own](api/README.md).

[Schema rules](api/README.md#rules-of-one-schema) and
[parameter rules](api/README.md#parameter-rules) are indexed by component name.
