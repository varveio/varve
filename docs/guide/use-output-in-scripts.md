# Use output in scripts

Read Varve's results and decide when your script can act on them.

## Before you begin

Use registered paths for the list and size checks, and a Bucket with a
known price line for the cost check. Have `jq` on your path.

For the example, add `work`, give Dana a run and register its output file.
Listing the public Bucket can take seconds and saves its object names
and sizes in your record. The Bucket owner pays for the LIST requests.
See [What a listing costs](../concepts/inventories.md#what-a-listing-costs).

<!-- example: seed=empty bucket=1000genomes -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve tag ./lab/runs/42 owner=dana
varve register ./lab/runs/42/out.dat
varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
varve inventory create 1000genomes
```

## 1. Choose a format and get every row

Use `-o json` to select fields by name. Use `-o tsv` for tab-separated
rows, with `--no-header` when your script expects data on the first line.
When you still need a table for a person, `--no-truncate` keeps long paths
visible. See [Output formats](../reference/output-formats.md).

For `summary`, TSV rows alone cannot tell you whether the read finished.
Before acting on counts, use JSON and check that `coverage` is `full` and
both `read_stopped` and `estimate` are absent or null. Check for missing
sizes separately.

Use `--all` where the command offers it. This example reads only the
record, but a long list takes more time and memory as Varve gathers its
pages.

<!-- example: continue -->
```console
$ result=$(varve find --tag owner=dana --all -o json) && \
  printf '%s\n' "$result" | jq -r '.items[].path | split("/") | last'
42
out.dat
```

The script prints the last component of each match. Use `--limit` in
place of `--all` when you want a preview. With a capped list,
`next_cursor` in JSON can tell you there are more rows.

## 2. Read exact figures

Check the observation's kind and coverage before using its byte count.
This command reads the saved observation and yields a number only for a
fully measured file. See [Size and space on disk](../concepts/sizes.md).

<!-- example: continue -->
```console
$ result=$(varve show ./lab/runs/42/out.dat -o json) && \
  printf '%s\n' "$result" | jq -e '.observation | select(.kind == "file" and .coverage == "full") | .entry.size_bytes // empty'
4096
```

Use the `du` result for an estimate from a saved Bucket listing. This
read sends no requests to the Bucket and leaves the record alone.

<!-- example: continue -->
```console
$ result=$(varve du 1000genomes: -d 0 -o json) && \
  printf '%s\n' "$result" | jq -er '.estimated_storage_cost.monthly_usd // empty'
16411.033600
```

`monthly_usd` is a decimal string when an estimate is available. Check
for `null` before converting it to a number for a comparison. For the
fields, see the [du reference](../reference/cli/du.md). For what an estimate
covers, see [Cost estimates](../concepts/cost-estimates.md).

## Check it worked

Check Varve's exit status before passing its output to `jq`. A result
can arrive on standard output even when the command exits with 1.

| Code | What happened |
| --- | --- |
| 0 | The command completed. A list can be empty or a reading partial. |
| 1 | The command could not do what you asked. |
| 2 | The command line was invalid. |
| 130 | The command was interrupted. |

In JSON mode, a rejected command line writes an error object to
standard error. Try a misspelled flag to check your error handling.
Varve rejects this example before sending a request.

<!-- example: continue exit=2 -->
```console
$ varve find -o json --colour
stderr> {
stderr>   "error": {
stderr>     "code": "INVALID_REQUEST",
stderr>     "details": {},
stderr>     "message": "unknown flag --colour",
stderr>     "request_id": null
stderr>   }
stderr> }
```

Branch on `error.code` and show `error.message` to the reader. Capture
standard error separately from the result, and leave `--verbose` off
when you parse it. The first command of a release that upgrades your
record also writes one `note:` line there, before any error object. See [Errors](../reference/errors.md) and [Exit codes](../reference/exit-codes.md).

## Next

[Refresh on a schedule](refresh-on-a-schedule.md)
