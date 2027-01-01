# Output formats and delivery

The command's format determines how the CLI prints its answer and when a caller can read it.

## Where it goes.

The CLI writes the command's result to standard output.
It writes errors, warnings, notes, progress and the lines of `--verbose` to standard error.
It prints nothing else: no banner, no hint to upgrade.

## Formats

For `-o` and `VARVE_OUTPUT`, the [CLI contract](../../cli/output_formats.yaml) lists the formats in `output_formats`.
Each row gives the format's `name` and describes it with its `help` followed by its `detail`.
Each command's `formats` entry lists the formats it takes.

| Source of a format the command does not take | What the CLI does |
|---|---|
| `-o` | Report a [command-line mistake](errors.md#command-line-mistakes). |
| `VARVE_OUTPUT` | Read the format as `table`. |

## JSON is the wire shape.

With `-o json`, the CLI prints the 2xx body that the [HTTP contract](../../openapi/paths/) defines for the command's operation.
It prints every member, with no additions, renamings or omissions.
It never substitutes a slug for an ID.
It indents by two spaces and ends the document with a newline.
The order of members is not part of the contract.

In JSON without a MACHINE, `varve machine show` prints the `own_machine` member of `getRecord`'s answer alone.
That member is the `Machine` that `getMachine` answers.
This is the one exception. No other command prints part of an answer.

In JSON, a command that waited prints its operation's answer with each inventory as `getInventory` last gave it.
`varve version` has no operation. Its JSON is `{"version", "commit",
"built_at"}`.

## Pages joined.

With `--all`, the CLI joins the pages into one body of the page's shape.
In `items` it puts every page's items in the order the pages answered.
It sets `next_cursor` to null.
It takes every other member from the last page, subject to the members below.

### Join listing information and warnings

Each `EntryPage` (`ls`) carries `listing` and `warnings`.

The CLI takes `listing` from the last page. If any page has `truncated` coverage, the CLI sets the joined `listing.coverage` to `truncated`.
It keeps the last page's `unread_entries_only` only if every truncated page supplied that member.
The CLI omits the member if the last page has `full` coverage or any truncated page omitted it.
When the joined listing has `truncated` coverage without that member, the CLI [marks aggregate figures as lower bounds](output-human.md#lower-bounds) in `table` and `wide` output.

An `ls` walk of more than one page from an inventory whose last page has a null `total` sets the joined `total` to the count of its `items`: the pages together are the level of one inventory version, each entry once ([`listEntries`](../api/listEntries.md#how-a-page-of-a-buckets-inventory-is-sized)).

The joined `warnings` has one entry for each `code` any page gave, in the order the codes first appeared.
Its `count` sums that code's counts, except for `unread_entries`.
That warning counts the whole storage on every page and keeps the last page's count.

### End the page walk

The walk ends at the first answer whose `next_cursor` is null.
A live listing that `--max-duration` stopped is such an answer.
In that case `listEntries` answers with no items, a null `total` and `truncated` coverage.
The joined body has the preceding pages' items, a null `total` and `truncated` coverage.
This stop gives exit code 0.

If a page fails, the CLI ends the command with exit 1 and writes the error to standard error.

| Format when a page fails during the walk | Standard output |
|---|---|
| `table`, `wide` or `json` | Empty. |
| `tsv` | Rows from pages that answered before the failure [have already printed](#rows-as-they-arrive) and stay. |

## Rows as they arrive.

With `--all` and `-o tsv`, the CLI streams the paged list in this order, holding nothing back for later pages:

1. Print the header with the first page.
2. Print each page's rows as soon as it answers, in page order.

A paged list keeps the operation's order, page after page. The CLI orders no row of a paged list itself.
This holds for every command whose `--all` sends `every page,
by cursor`.
A list the CLI arranges (`du`, `find --group-by`) has one answer and no pages.

When every page answers, streamed standard output matches deferred output byte for byte.
When a page fails during TSV streaming, the preceding rows remain on standard output and the exit code is 1.
A streaming reader checks the exit code before trusting that it has all the rows.
A command whose first page fails prints nothing on standard output.

With `table` or `wide`, the CLI waits for the last page because a column is as wide as its widest cell.
With `-o json`, the CLI prints the joined body as one document, whole or not at all.

## A failure in JSON.

With `-o json`, if the operation did not answer 2xx, the CLI prints nothing on standard output.
On standard error it prints the contract's error object as the server sent it: `{"error": {"code", "message",
"details", "request_id"}}`.
Nothing else goes to standard error except the lines `--verbose` requests, which come before the object.
For a failure the CLI finds itself, it prints the same shape with the code and details from [Errors](errors.md).

When the operation did answer, the CLI writes the answer to standard output whatever the exit code.
Standard error is empty except for the requested verbose lines.
An inventory that ended `failed` is in the answer.

One command is the exception: `patterns` refuses a Filesystem TARGET that is no folder after `getPathPatterns` answered ([*Refuse a TARGET that is no folder*](commands/patterns-inventory.md#refuse-a-target-that-is-no-folder)).
It prints nothing on standard output and the failure on standard error, as for an operation that did not answer.

## `--verbose`

The CLI adds lines on standard error that begin `verbose: `, for each target as it reads it and each request as it makes it.
Their wording is not part of the contract.
They hide of a typed word what every other line hides ([an address](errors.md#command-line-mistakes), [another word](targets-uris.md#refuse-an-address-without-its-colon)).
In text relayed from the conversion of a report, in these lines and in the error with the flag or without, Varve hides that part of the LOCATION in the word, in its absolute path and in the folders above, even when the file is there; this does not cover another spelling of it, a path from which a `..` of the word takes its NAME, or a secret Varve was never given.
The CLI prints them in every format, including `-o json`.
For example, `varve -v ls -o json` writes the same answer to standard output as without the flag and its lines to standard error.

For a [JSON failure](#a-failure-in-json) with `-o json`, the CLI writes its verbose lines to standard error first.
It then prints the error object there, once and last.
Standard output is as it is without the flag.
A line of the flag always begins `verbose: `, and no line of the error object does.
