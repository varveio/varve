# Errors

The CLI gives each exit code its meaning in the closed table `exit_codes` of [the CLI contract](../../cli/exit_codes.yaml). Read its `help` and then its `detail`.

## Decide which error to report

When a command-line mistake and a failure both apply, the CLI finds the mistake first and returns exit code 2. The next two checks are exceptions.

For the [region check of `storage edit`](commands/storage-edit.md), read the storage first. Report a failed read as its own error. The region mistake gives exit 2 only after a read that answered.

For `relink`, resolve SRC and DST using the [reads that resolve what was typed](one-command-one-operation.md#reads-that-resolve-what-was-typed).
A slug and an ID can name the same storage. A local path carries no storage ID.
Report a target that does not resolve as its own error, as for any other command.
When both resolve to different storages, the command exits 2 and sends no `relinkPath` request. This exit 2 applies only when both targets resolved.

## Choose the mistake for a typed address

The [command-line mistakes table](#command-line-mistakes) gives the sentences. Here PATH covers both the operand for adding storage and the path flag.

| When two checks apply to the same typed word | Which mistake wins |
|---|---|
| A TARGET, PATH, LOCATION or STORAGE begins with a scheme and it contains a [signature parameter](targets-uris.md#refuse-a-signature-in-a-typed-address) | The signature mistake wins over every other mistake for that word. |
| A TARGET begins with a scheme Varve does not read and its head cannot be a slug | If the signature check passes, report the unsupported scheme. |
| A URI given when adding storage has an at sign, question mark, hash or percent sign in its bucket, container or the account component of an Azure URI | If the signature check passes, report the invalid Bucket URI even if the S3 region is missing or a key follows the bucket. |

## Print a text error

In `table`, `wide` and `tsv`, write one line on standard error with `error: ` followed by a sentence.
Then write zero or more lines, each with two spaces, a label, `: ` and a next step. The CLI prints nothing on standard output, with the following exceptions.

If a page fails after the CLI has printed rows of `tsv`, those [rows are already on standard output](output-formats.md#rows-as-they-arrive).
An entry's `exit_1_when` may print this error form after an answer. The entry then says what standard output holds (`du`).

    error: work:atlas/runs/43 is not registered
      nearest registered path: work:atlas
      to register it: varve register work:atlas/runs/43

The CLI builds the sentence and steps from the error's `code` and `details` using the `errors` table of the [CLI contract](../../cli/errors/).
It prints a path as a TARGET and a command step as a command the caller can run.
Where the table says *the message*, or does not list the code, the sentence is the error's `message` as the server wrote it.

<a id="command-steps"></a>

## Format command steps and command-line mistakes

A step that is a command runs as it is printed. A word in capitals stands for a value only the user has (`--s3-region REGION`, `--slug SLUG`, `INVENTORY`, `FILE`).
Only those values need filling in. A step leaves out no flag that its command needs.

Print each command word that comes from the error or from what was typed so that a shell reads it as one word.
This includes a path, a TARGET, a URI or a slug. Leave the word bare when it holds only ASCII letters, digits and the characters `_ @ % + = : , . / -`.
Otherwise use single quotes, writing each single quote in the word as `'\''`.

    to register it: varve register 'work:my runs/42'

On Windows a backslash is one of those characters, and there a word
that needs quoting, or that starts with `@`, is put in double quotes.

For a command word containing a character [Hostile names](output-names.md#hostile-names) replaces, use [The form to type](output-names.md#the-form-to-type).
A POSIX shell reads the one `$'…'` word as the word itself. Never use the table spelling for such a command word.

    to register it: varve register $'second:line\nbreak'

On Windows, whose shells have no quoting that carries such a character,
and for a word that holds U+0000, which no word of a command line can
hold, no command is printed: the step keeps its label and says why in
place of the command, `to register it: no command can be printed, since
it holds a character that cannot be typed here; -o json has it exactly`.
On Windows the fallback also applies when the word contains `$`, a
backquote, `"`, `“`, `”` or `„`, is the stop-parsing token `--%`, or
needs double quotes and ends in a backslash. Only the command of a
step is quoted.
The sentence, and a step that is no command (`nearest registered path:
work:atlas`), print a path bare, as a table does.

And the command reads or changes the same record as the command that
failed: the flags that chose its connection, when they were typed to it
(`--endpoint`, `--token-file`, `--allow-http-host`), are put after
`varve` in each step that is a command, as they were typed and quoted as
above. Only a flag that the connection uses is: `--token-file` for an
`http://` or `https://` endpoint, and the one `--allow-http-host` that
admits the host of an `http://` endpoint. A setting from the environment (`VARVE_ENDPOINT`) is not, since
the shell that ran the command still has it, and no step ever prints a
token. Nor does a step repeat what may be a secret. A step that is a
command is left out whole when the command would need a word or a flag's
value of which a message [hides a part](#what-a-message-hides), an
`--endpoint` of which a message hides a part, or a `--token-file` that
names no file of a token, which may be the token itself. But the step of
`inventory import` that says how to start the server has LOCATION as a
message prints it, with `[redacted]`.
After `varve --endpoint unix:/S show second:two-record`:

    error: second:two-record is not registered
      to register it: varve --endpoint unix:/S register second:two-record

A step of a mistake of the command line (below) has none of them, but for the `find` that a [`--facet` without `@`](commands/find.md#count-the-values-of-an-attribute) gives.

<a id="what-a-message-hides"></a>

**What a message hides.** A word that was typed, a flag's value, and
`VARVE_ENDPOINT`, `VARVE_TOKEN_FILE`, `VARVE_MACHINE` and
`VARVE_PATH_MAP` print without what may be a credential in them, in the
sentence of an error, its `details` and a line of `--verbose`, in text
and with `-o json`. Each side of a `KEY=VALUE` whose KEY has no `:` and
no `/` is read by itself, and any other word as a whole.

| What was typed | How it prints |
|---|---|
| User information of an address that begins a word | `https://[redacted]@h/x` ([the rule](#command-line-mistakes), in the row of a scheme Varve does not read) |
| `NAME:SECRET@REST` where NAME can be no slug or ID | `[redacted]@REST` ([the rule](targets-uris.md#refuse-an-address-without-its-colon)) |
| The token of a Vercel Blob store, `vercel_blob_rw_…`, anywhere in a word | `[redacted]`. In text, a step may say where it belongs: `to give a Vercel Blob store's token: set BLOB_READ_WRITE_TOKEN in the environment` |
| `--endpoint` or `VARVE_ENDPOINT` | `https://[redacted]@h/x[redacted]`: without its user information, query and fragment. Its host, port and path print as typed, in a step too. One that is no URL prints as `[redacted]`, after its scheme where it has one, as `https://[redacted]`. But these print as typed where they have no `@`: a host's name in lower case (`localhost`), `HOST:PORT` with a path or without (`localhost:7410/base`), where a HOST in brackets is an IP address, an absolute path (`/run/varve.sock`), and an address of another scheme (`ftp://host/x`) |
| `--token-file` or `VARVE_TOKEN_FILE` | Not at all ([a file that cannot be read](files-and-the-environment.md#a-token-file-that-cannot-be-read)). A step repeats `--token-file` only when it names the file of a token |

This changes what is printed, and nothing that is accepted, sent or
stored. The rule does not cover these, which may print whole:

- a path or a setting in the record, and the answer of an operation;
- the text of a query, in a message, a step and a line of `--verbose`:
  `--query`, the terms of `search`, and the `query` of a request, which
  also has the tags that `du`, `find` and `search` select by. Only a
  store's token is hidden in it;
- with `-o json`, the `error` of an item of `register -f` that repeats
  something else than the item's path;
- the name of a flag that does not exist, up to the first `:`, `/`, `@`,
  `?` or `#`;
- the query or the fragment of an address that is not the endpoint,
  except [a signature](targets-uris.md#refuse-a-signature-in-a-typed-address)
  in an address operand;
- `VARVE_SITE`, `VARVE_HOME`, and the flags `--site` and `--base-path` of `ui`;
- a name in the FILE of `register -f`: a member, or the key of a tag or an
  attribute.

<a id="command-line-mistakes"></a>

**The command line's own mistakes** are exit 2, with one step that points
at the help of the command typed (after the steps of a SIZE, DURATION or TIME, below, or of a [`--facet` without `@`](commands/find.md#count-the-values-of-an-attribute)),
and never the usage itself:

    error: unknown flag --colour
      see: varve find --help

| Mistake | Sentence |
|---|---|
| a command that does not exist | `unknown command "WORD"`, the one word that is not a command; the step names the help of the group it was typed in (`varve --help`, `varve storage --help`) |
| one of the twelve words for moving, copying, reading or deleting data, or the word `add`, typed as the command at the top ([*Words for data*](words-and-letters-kept-for-later.md)). This row is before the row above | the `sentence` of the word in `reserved.data_words`, and its `step` in place of the step that names a help page |
| a flag the command does not take | `unknown flag --NAME`, or `unknown flag -X`. From the first `:`, `/`, `@`, `?` or `#` on, NAME prints as `[redacted]`: an address typed without the space before it may hold a secret |
| an operand missing | `varve COMMAND needs OPERAND`, the first that is missing, by its name in the entry's `arguments` |
| an operand too many | `varve COMMAND takes N operand(s), got M`; `takes at most N operand(s), got M` when one is optional |
| a flag that must be given (the flag's `required`) is not | `varve COMMAND needs --NAME` |
| a flag without its value | `--NAME needs FORM` |
| a flag's value of the wrong form: not a whole number, not `KEY=VALUE`, a size, time or duration that cannot be read, a word outside the flag's `one_of` | `--NAME needs FORM, got "VALUE"`. For a SIZE, a DURATION or a TIME, a step comes before the one that names the help and says what [the form](../quantities.md) takes: `SIZE: a number and a unit, as 10GiB, 500M or 1.5TB`, `DURATION: a number and s, m, h, d or w, as 90s, 1.5h, 1h30m or 2w; at least 1s`, or `TIME: a day in UTC as 2026-01-31, a minute as "2026-01-31 09:00 UTC", an RFC 3339 time as 2026-01-31T09:00:00Z, now or now-90d; 90d alone is now-90d`. Where the value is of the form and names nothing, the step says why instead: `SIZE: too large; a size is at most 9223372036854775807 bytes, just under 8 EiB`, `DURATION: too long; a duration is at most 9223372036.854775807s, about 292 years`, which a TIME says too, or `TIME: no such day`. For `--endpoint` or `VARVE_ENDPOINT`, the step is `URL: http://HOST:PORT, https://HOST or https://HOST:PORT, unix:///PATH, or on Windows npipe:///NAME`, and there is none for a value that is empty or is not UTF-8. VALUE prints without [what a message hides](#what-a-message-hides) |
| An empty tag value, `KEY=`, as an operand of `tag` or in `--tag` of any command that writes tags: `edit`, `register`, and `add` and `edit` of `storage`, `machine` and `cloud-account` | Before resolving the operand, print `tag "KEY" needs a value`. |
| two flags that exclude each other (the entry's `excludes`, named in that order), or one key set and removed in one call | `--A and --B cannot be used together`, and for `--read-large` of `patterns` the reason after a colon: `--read-large and --anonymous cannot be used together: --read-large reads an inventory, which an unrecorded Bucket does not have`, and `--read-large reads the inventory in use` with `--live` |
| a flag given without the flag it needs (the entry's `needs`) | `--A needs --B` |
| on `tag`, a flag of the other form: `--no-refresh` or `--exact` in the list form, which is `--list` and also no operand at all; `--include-varve`, `--limit` or `--all` in the form with TARGET | as the two rows above, with `--list` the other flag whether or not it was typed: `--list and --no-refresh cannot be used together`, `--list and --exact cannot be used together`; `--include-varve needs --list`, `--limit needs --list`, `--all needs --list`. This row is the whole rule for which form takes those three flags, none of which has a `needs` in the entry: each belongs to the list form, with `--list` typed or without, and to no other. It decides the form a flag belongs to and nothing else about it: in the list form the entry's `excludes` holds as it does in every command, so `varve tag --limit 10 --all` is the mistake `--limit and --all cannot be used together`, as `varve tag --list --limit 10 --all` is, and `listTagKeys` is not called |
| no flag at all, on a command that needs one (the entry's `needs_one_of`) | `varve COMMAND needs something to change` |
| a format the command does not take | `varve COMMAND has no -o FORMAT` |
| a help topic or command that does not exist | `"WORD" is not a command or a topic`; the step is `see: varve --help`. `varve help` and one of the twelve words for data, or `add`, is the row of that word, above |
| a TARGET, a PATH (the operand of `storage add`, and `--path`), a LOCATION or a STORAGE that begins with a scheme and has a signature parameter ([signature checks](targets-uris.md#refuse-a-signature-in-a-typed-address)). This row is before every other row for such a word, the three below included: it is asked of the word as it was typed, before the word is read as anything | `Remove the signature query from the address and try again.`, as it stands, with the step that names the help of the command. For a TARGET, the step `to name a key that holds this text: type STORAGE:KEY, as in archive:report?token=x` is before that one. The word is not printed, there or anywhere: with `-o json` the mistake has that sentence as its `message` and empty `details` |
| a TARGET, a PATH, a LOCATION or a STORAGE that is [an address without its colon](targets-uris.md#refuse-an-address-without-its-colon) (`s3//KEY:SECRET@bucket`), or has a credential where such an address has one. This row is before the two below | `"WORD" has no colon after its scheme: an address begins SCHEME://[redacted]`, or `"WORD" may hold a credential, so it is not read as a path`, with all of WORD that may be a secret printed as `[redacted]`. Except for a STORAGE, the step `to name a local folder: type it with ./ before it, or its full path` is before the one that names the help |
| a word that cannot be the operand asked for: a STORAGE, MACHINE or CLOUD_ACCOUNT with a `/` or with a `:` before its end, but for a STORAGE that is a machine's slug or ID, `:` and an absolute path, and for the STORAGE of an `inventory` command that is a Bucket's URI with no key ([operand forms](targets-operands.md#read-a-slug-or-id)); an INVENTORY that is not `inv_` and twenty characters; a TARGET that is empty or whose `HEAD` can be no slug; a SHELL that does not exist; a URI of `storage add` or `storage check` whose bucket or container, or the account of `az://`, holds `@`, `?` or `#` (a user, a query or a fragment). Of the rows of `storage add` below, that last case is before the row of a URI without `--s3-region` and before the row of a key: such a URI is this mistake with `--s3-region` or without, and with a key after its bucket or without | `"WORD" is not ` and what was asked for: `a STORAGE`, `a MACHINE`, `a CLOUD_ACCOUNT`, `an INVENTORY (inv_…)`, `a TARGET`, `a SHELL`, `a Bucket URI`. A word that begins with `NAME:SECRET@`, where NAME can be no slug or ID and is not one letter, prints as `[redacted]@` and what follows its last `@` ([the rule](targets-uris.md#refuse-an-address-without-its-colon)). The URI is printed as the row below prints a word (`"s3://[redacted]@bucket" is not a Bucket URI` for `varve storage add 's3://u:SECRET@bucket'`) |
| a TARGET, a PATH (the operand of `storage add`, and `--path`) or a LOCATION that begins with a scheme Varve does not read ([scheme recognition](targets-uris.md#recognize-a-scheme)). For a TARGET this row is before the row above: the scheme is found first, whatever stands before `://` | `WORD has a scheme Varve does not read`, WORD as it was typed (`http://example.com/x has a scheme Varve does not read`), but for user information: where WORD holds an `@` before the first `/`, `?` or `#` that follows `://`, what stands between `://` and the last such `@` is printed as `[redacted]` (`https://[redacted]@example.com/x has a scheme Varve does not read` for `https://u:p@example.com/x`). Where that part has no `@` and may still hold a credential, all that follows `://` is printed as `[redacted]`: an encoded `@` (`%40`), a `:` that no port follows (`https://u:p/w@h`), and in a Bucket's URI, which has no port, any `:` or percent-encoded character (`s3://[redacted] names no Bucket of this record` for `s3://NAME:SECRET/key`, `s3://BUCKET:9000/key` and `s3://TENANT:BUCKET/key` alike). Nothing else of the word is masked: a query, a fragment and an `@` in a path or a key are printed as they were typed, and a word that has a signature parameter, in an address operand covered by the row above (a TARGET, a PATH, a LOCATION or a STORAGE; [signature checks](targets-uris.md#refuse-a-signature-in-a-typed-address)), is the mistake of that row and is not printed at all. Every word that was typed and begins with a scheme, in any case, is printed so wherever a message, its `details` or a step names it: a TARGET, a STORAGE or MACHINE that is not one (`"HTTPS://[redacted]@h/x" is not a TARGET`), an INVENTORY that is not one, a PATH, a URI that names no Bucket, a URI of `storage add` that is not a Bucket URI (`"s3://[redacted]@bucket/key" is not a Bucket URI` for `s3://u:SECRET@bucket/key`), and the URI of `storage add` that has no `--s3-region` or names a key. A scheme that no slug can be ([look up the HEAD](targets-forms.md#look-up-the-head)), an alias scheme included, counts with any number of slashes after its colon, or none: `s3:/u:SECRET@bucket`, `s3:u:SECRET@bucket` and `s3:///u:SECRET@bucket` are printed as `s3:/[redacted]@bucket`, `s3:[redacted]@bucket` and `s3:///[redacted]@bucket`. So does any scheme followed by `://` and more slashes. Excepted are `file`, whose path may hold an `@`, and an `hdfs` address without a nameservice where no `:` is before the `@`. A PATH or a LOCATION that is such an address with fewer than two slashes is the mistake `"WORD" is not a PATH`, or `a LOCATION`: it is not looked for on the disk or sent. A step that would hold the user information masked from the word is left out |
| `storage add s3://BUCKET` without `--s3-region` | `s3://BUCKET needs --s3-region` |
| `storage add` or `storage check` of `s3://BUCKET` without `--endpoint-url`, and `storage edit` of an S3 Bucket that has no endpoint, with a `--s3-region` that is not shaped like the name of an AWS region: lowercase letters and digits in at least three parts joined by `-`, the last part a number (`us-east-1`, `eu-central-2`, `us-gov-west-1`, `cn-north-1`). Only the shape is checked: the command line keeps no list of regions and asks no provider. With an endpoint any region is sent, since an S3-compatible store names its own. `storage edit` finds this mistake after the one read it makes to know whether the Bucket has an endpoint, and writes nothing | `--s3-region needs an AWS region such as us-east-1, got "REGION"` |
| `storage check STORAGE` with a flag of the command | `--NAME is taken only with a URI: a recorded Bucket is checked by its own settings` |
| `storage add`, or `storage check` of a URI, with a flag whose `for` is not the form of the operand | `--NAME cannot be used with a path`, or `with s3://`, `with gs://`, `with az://`, `with vercel://`, by the operand |
| `storage add` or `storage check` with a URI that has a key after its bucket or container; one `/` at the end is no key | `URI names a key; the Bucket's URI is ` and the URI without its key (`s3://example-archive/atlas names a key; the Bucket's URI is s3://example-archive`) |
| the FILE of `register -f` cannot be read, is not one JSON object, has no `items`, or has a member that is not `items` | `FILE: ` and what is wrong, FILE as it was typed and `standard input` for `-`; for such a member, `FILE: "MEMBER" is not a member of a file of paths; it holds items alone` |
| the FILE of `register -f` gives one member name twice in one object, at any depth: `items` itself, a member of an item, a key of an item's `tags` or `attributes`. The file is read by the rule of the operation ([*A member given twice*](../api/request-checks.md#a-member-given-twice)), since the command line reads it before any request and would otherwise send one of the two values. The order is the operation's ([*The first checks of a body*](../api/request-checks.md#the-first-checks-of-a-body)): once the file has been read as JSON, it is looked through for a name given twice before its envelope or any item is checked, so this row is before every part of the row above but a file that cannot be read or is not JSON. A file `{"bogus": 0, "items": [], "items": []}` is this mistake, with FIELD `items`, and not the member `bogus` of the row above. Of several names given twice, the one reported is the one whose second occurrence comes first in the file. It is a mistake of the command line, exit 2, and no request is made | `FILE: FIELD is given twice`, FIELD as that rule writes `details.field`, from the top of the file: `runs.json: items[2].tags.team is given twice` |
| on `relink`, SRC and DST in different storages | `SRC and DST are in different storages: relink keeps a path in its storage` |
| a plain `http://` endpoint that names a host which is neither loopback nor allowed | `ENDPOINT is plain http to another machine; --allow-http-host HOST allows it` |
| `--no-wait` without an endpoint | `--no-wait needs a server (--endpoint)` |
| a setting from the environment that cannot be read (`VARVE_PATH_MAP`, `VARVE_DROP_OFF_KIND`; never `VARVE_OUTPUT`) | `VARVE_NAME: ` and what is wrong, without [what a message hides](#what-a-message-hides) |

## Apply the file checks in order

When registering paths from a file, choose the mistake in this order.

1. If the CLI cannot read the file or parse it as JSON, report the file error.
2. In the parsed JSON, check for a repeated name in the same object at any depth. If several names repeat, report the name whose second occurrence comes first.
3. If the parsed file contains no repeated name in one object, check the envelope and its items.

## Read the expected form of a flag value

For FORM, use the word the entry gives the flag's value (`N`, `KEY=VALUE`, `SIZE`).
For a flag with `one_of`, join those words with `, ` and a last ` or ` (`name, kind, size, files or modified`).

The CLI checks the form of a value and nothing more.
It sends a number out of range and any word the operation takes as it is (`--kind`, `--provider`, `--status`). If the operation refuses, show its refusal.

## Print a command-line mistake as JSON

With `-o json`, print a command-line mistake as an error object. Use `INVALID_REQUEST` as its code, the sentence as `message`, empty `details` and a null `request_id`, subject to the two exceptions below.

Before a command is known, use the same object for an unknown command or an unknown flag before it when `-o json` is given or `VARVE_OUTPUT` is `json`.
With no command to take the format, read `VARVE_OUTPUT` as given.

A member given twice in the FILE of `register -f` has `details.field`, as the operation's refusal of such a body has.
A [word for data](words-and-letters-kept-for-later.md) has the code `NOT_A_DATA_TOOL` and `details.word`.
Both give exit code 2, as for every command-line mistake.

## Error sentences and steps

- [Path and placement errors](errors-paths.md)
- [Storage errors](errors-storage.md)
- [Inventory errors](errors-inventories.md)

## The incomplete read sentence

Two refresh refusals use this sentence: one with --require-full, and one for [an unregistered folder](../api/refreshPath-unregistered-folder.md#refuse-a-read-that-cannot-publish) with an omission the inventory cannot record (`refreshPath`).
Print a step only if the command sent --require-full.

Inside a registration receipt (`refresh.error`), `register` prints the error message in its warning. Omit both the sentence and the step.

## The invalid request sentence

For `storage add` and `storage edit`, replace the server’s message in human output only if `details.field` is `cloud_account_id` and the account belongs to another provider.
For example, print `this Google Cloud Storage bucket needs a Google Cloud account`. Choose the names for the provider and account as follows.

| Provider | Account |
|---|---|
| `Amazon S3` | `an AWS account` |
| `Google Cloud Storage` | `a Google Cloud account` |
| `Azure Blob Storage` | `an Azure account` |

With `-o json`, return the entire server error.
For a URI that names several Buckets, the CLI prints `URI names N Buckets (SLUG, SLUG); name one by its slug`, with the slugs in order.

## The unavailable server sentence

| Source of the error | Sentence |
|---|---|
| The server answered | Use its message, with or without an endpoint. For an unwritable record, print `the record cannot be written: ` and the reason, through `--endpoint` as on the record’s own machine. |
| Without an endpoint, the user home is unset and no `VARVE_HOME` was given | Report the missing home and ask the user to set `VARVE_HOME`. |
| The local record file is unreadable as a database or belongs to another application | Name the file and explain how to choose another record folder. |
| SQLite reports damage while opening the local record | Name the file, say it may be damaged and point to the restore guide. |
| A newer Varve wrote the local record | Name the file and advise using that version or setting `VARVE_HOME` to another record folder. |
| An endpoint was given and no answer came because the connection failed or the socket is absent | The CLI prints `the server at ENDPOINT cannot be reached`. Example: `the server at http://127.0.0.1:1 cannot be reached`. |
| An endpoint was given and answered 429 without Varve's error, as a proxy that limits requests does | The CLI prints `the server is limiting requests; try again in a moment`, or `in N seconds` for the answer's `Retry-After`. It first asks a read sent with `GET` again, at most twice, after that wait or a second without one, when the wait is at most 10 seconds. |
| An endpoint was given and answered 500 or above without Varve's error | The CLI prints `the server is unavailable right now`. |
| An endpoint was given and answered any other failure without Varve's error, as an address with no Varve server does | The CLI prints `no Varve server answered at ENDPOINT: check the address (a server under a base path is addressed with it, e.g. https://host/path)`. None of these calls the failure a fault in Varve. |

## The lower bound step

Follow [the incomplete read sentence](#the-incomplete-read-sentence), for a registered path and for an unregistered folder alike.
Print `to keep what can be read, as a lower bound: leave out --require-full`.
Without the flag, a folder that is not registered keeps what the read found as a lower bound, as a registered path does.

## The folder selection step

When `storage add` of a folder returns `details.field` equal to `filesystem.path`, print advice without a command.
In the sentence, print the quoted PATH operand in place of `"filesystem.path"`.
Use `to add a folder: choose an existing folder that is not a symbolic link`.

## The cloud account selection step

For `storage add` and `storage edit`, apply the [provider check](#the-invalid-request-sentence) when `details.field` is `cloud_account_id`.
If the account belongs to another provider, print advice without a command: `to link it: choose an account for the same provider`.

## The batch size step

For `register -f`, `details.limit_bytes` in the refusal means the request built from FILE exceeds the [body size limit](../api/request-checks.md#the-size-of-a-body) in `spec/api/request-checks.md`.
Print advice without a command: `to register them all: give the paths in several files, each under 1 MiB`.

## The client reader step

`details.reason` is `client_reader` when the server refused to read a Bucket whose reader is `client` ([*Reading storage on the client or the server*](one-command-one-operation.md#reading-storage-on-the-client-or-the-server)).
The Bucket's reader can have changed after the command read it. Print the first step that applies.

| Command | Step |
|---|---|
| `refresh` of a target below the root | `to refresh it on this client: ` and the command again |
| Any other, such as `ls`, `du`, `patterns` or `inventory resume` | `to list it on this client: varve inventory create SLUG` |

## The server base address step

When the endpoint's path ends in `/api/v1`, give advice without a command: `give the server's base address without /api/v1: Varve adds the API path`.

## The token refusal sentence

| What the command sent | Sentence |
|---|---|
| No token | `the server at ENDPOINT needs a token` |
| A token the server refused | `the server at ENDPOINT requires a valid token` |

## The unwritable record step

Without an endpoint, if permissions prevent reading or writing the record's folder, give advice without a command.
Print `to use another record folder: set VARVE_HOME to a writable directory`.
