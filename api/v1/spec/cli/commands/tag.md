# varve tag: rules

- `varve tag TARGET` with no pair is the mistake `varve tag needs KEY=VALUE`

- An empty value in `KEY=` is the command-line mistake `tag "KEY" needs a value`. Exit 2 before resolving TARGET.

- The list form is `--list`, and also no operand at all; the form with TARGET is every other. `--include-varve`, `--limit` and `--all` belong to the list form however it was chosen, and `--no-refresh` and `--exact` to the form with TARGET. So `varve tag --include-varve` calls `listTagKeys` with `include_varve: true`, as `varve tag --list --include-varve` does, and `varve tag TARGET KEY=VALUE --include-varve` is the mistake `--include-varve needs --list`, as `--limit N` there is `--limit needs --list` and `--all` there is `--all needs --list`. Belonging to the list form is all this says of the three: `--limit` and `--all` still exclude each other in it (the entry's `excludes`), so `varve tag --limit 10 --all` is the mistake `--limit and --all cannot be used together`, with `--list` typed or without; `varve tag --no-refresh` is the mistake `--list and --no-refresh cannot be used together`, as it is with `--list` typed, as `--exact` is `--list and --exact cannot be used together`, and `listTagKeys` is not called. The list form takes at most one operand, the KEY, and only with `--list`

- When the command sends a Bucket's credentials to an endpoint whose scheme is `http`, it prints the note `storage add` prints for that Bucket, in the same words and with the same step (`storage add`), on standard error: once for the endpoint in a run of varve, and whether or not the command failed. It sends them for a live read that learns [which path was meant](../one-command-one-operation.md#reads-that-learn-which-path-was-meant), and for the first reading of a path it registers, when that reading was a live read made or tried: the answer's `refresh.source` is `live`, or `refresh.outcome` is `failed`. It is never printed when the Bucket is asked nothing: not when no reading was taken (`refresh.outcome` is `skipped`, as with --no-refresh, for a path registered already, and for a Bucket whose live listing is off), and not when the reading was of the inventory in use (`refresh.source` is `inventory`), nor in the list form, which reads the record alone. Nor is it printed with `-o json`

## The tagged path receipt

| Format with TARGET | Result |
|---|---|
| `table` | Print [the edit receipt](edit.md), including its note about Filesystems below a tagged folder. |
| `tsv` | Use the `registered` columns of `paths --nearest` with `-o tsv`, from the returned `registration`. Apply [the header and single-row rules, including `--no-header`](../output-columns.md#one-item-in-tsv). |
| `wide` | Report a command-line mistake. |

## The PATHS column

When listing values with `--list KEY`, use `basis: effective`. Count each registered path under the value it sets or inherits.
When listing keys (the list form without KEY), read `listTagKeys` and count only the paths that set each key.

For example, one path sets `project=alpha` and two registered paths below inherit it because neither sets `project`.
The command `varve tag --list project` prints 3 under PATHS for `alpha`.
Listing the keys prints 1 for `project`.
