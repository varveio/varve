# How Varve prints names safely

Why does Varve show a name you cannot type back as printed? A name can contain
a character that starts a new line or changes the order of letters on screen.
Varve makes that character visible in human output. Use **Type as** for a
shell command and the path field for a program.

## One folder with a line feed

Start in an empty scratch directory in Bash with a fresh local record.
The folder below has five characters in its name. The fourth is a line feed.
The filter on the receipt (`register`'s confirmation output) shortens the
enclosing directories to `…/` so the two spellings can be read together.
Use the full **Type as** line from the unfiltered receipt when copying the
target.

```console
$ mkdir $'run\n1'
$ varve storage add . --slug work | sed -n '1p'
Added Filesystem work
$ varve register $'./run\n1' --no-refresh | sed -n '/^Path:/p; /^Type as:/p' | sed -E 's|work:.*/|work:…/|'
Path:           work:…/run\u{A}1
Type as:        $'work:…/run\n1'
$ varve show $'./run\n1' -o json | jq -c '.path | split("/") | last'
"run\n1"
$ varve show $'./run\n1' -o tsv --no-header | cut -f2 | sed 's|.*/||'
run\n1
```

On the **Path** line, the five visible characters `\u{A}` stand for one
line feed. On the **Type as** line, Bash reads `\n` inside `$'…'` and puts
that line feed into a single argument. The last two commands select the
folder name alone. The JSON string and the TSV field both spell the line
feed `\n`, but each follows its own format's rules.

```mermaid
flowchart LR
    P["Stored path with a line feed"] --> H["Human output"]
    H --> D["Path shows the code point"]
    H --> T["Type as shows one shell word"]
    T --> B["Bash restores the line feed"]
    P --> J["JSON string"]
    P --> V["TSV field"]
```

## How each spelling is made

- **Human text.** A line feed could split one row in two. An escape
  character could start a terminal command. U+202E, the right-to-left
  override, could make a suffix appear backwards. Varve prints each
  control character, Unicode format character (an invisible character that
  affects how text is displayed), line separator (U+2028) and paragraph
  separator (U+2029) as `\u{HEX}`, in uppercase without
  leading zeros. A backslash stays visible, so a literal `\u{A}` can
  look exactly like the line feed above.
  [hostile](../../internal/cli/text.go) · [printable](../../internal/cli/text.go) · [TestWriteListEscapesHostileValues](../../internal/cli/table_test.go)
- **Spaces in paths.** Table padding could hide a space at either end
  of a name. Varve splits the path at each slash and prints an ordinary
  space in the first or last position of each component as `\u{20}`.
  Interior spaces keep their spelling.
  [printablePath](../../internal/cli/text.go) · [printableTarget](../../internal/cli/text.go) · [TestOutputsEscapeAnEndSpace](../../internal/cli/text_test.go)
- **The form to type.** Varve constructs this word from the original
  target. For a control or format character it uses Bash's `$'…'`
  quoting, with short escapes for line feed, tab and carriage return
  and octal byte escapes for the other replaced characters. Backslashes
  and single quotes are escaped inside the word. If only an end space
  or the literal characters `\u{` need distinguishing, ordinary single
  quotes preserve them. A table note counts the affected rows, and a
  wide list supplies the full words in **TYPE AS**.
  [formToType](../../internal/cli/typeas.go) · [dollarWord](../../internal/cli/typeas.go) · [noteUntyped](../../internal/cli/typeas.go) · [typeAsColumn](../../internal/cli/typeas.go) · [TestFormToType](../../internal/cli/typeas_test.go) · [TestOutputsEscapeAnEndSpace](../../internal/cli/text_test.go)
- **Machine output.** The CLI prints the path string as the server sent it,
  indenting the JSON response and escaping C1 controls (U+0080–U+009F) using
  JSON's four-digit Unicode escape. TSV escapes backslash, tab, line
  feed and carriage return as `\\`, `\t`, `\n` and `\r`. Other controls
  use `\u{HEX}`. A format character such as U+202E and a space at an end
  pass through TSV literally. For scripts, see [Use output in scripts](../guide/use-output-in-scripts.md).
  For column names and nulls, see [Output formats](../reference/output-formats.md).
  [writeJSON](../../internal/cli/table.go) · [escapeC1](../../internal/cli/table.go) · [tsvEscape](../../internal/cli/table.go) · [TestWriteJSONEscapesC1Controls](../../internal/cli/table_test.go) · [TestWriteListEscapesHostileValues](../../internal/cli/table_test.go)

## A pasted signed link

A signed link is a provider's address with a temporary password after
the `?`, for example `https://bucket.example/report?X-Amz-Signature=demo`.
Varve never uses a signed link to read storage. When an address that starts
with a scheme such as `s3://` is typed, the CLI checks its query before
interpreting the address. A signed-URL parameter after `?` or `#` listed in
[targets-uris.md](../../api/v1/spec/cli/targets-uris.md#refuse-a-signature-in-a-typed-address)
(such as `sig`, `token=`, `X-Amz-*=` or `X-Goog-*=`, ignoring case) causes
exit 2 before any request or write, with the message
“Remove the signature query from the address and try again.”
[refuseAddress](../../internal/cli/target.go) · [TestRefuseTypedSignature](../../internal/cli/signature_test.go)

Which field holds the query decides what is printed. For a stored S3
endpoint, storage details and the wide and TSV endpoint columns replace the
tail starting at `?` or `#` with `[redacted]`. Storage JSON carries the server's value.
For a stored name or description, the query text remains visible in every
format, including human output. A real key containing those characters
can be addressed as `archive:report?sig=x`. See the
[signed-address error](../guide/troubleshooting.md#remove-the-signature-query-from-the-address-and-try-again).
[redactedEndpoint](../../internal/cli/endpoint.go) · [storageDetails](../../internal/cli/storage.go) · [storageColumns](../../internal/cli/storage.go) · [newStorageShow](../../internal/cli/storage.go) · [TestStorageAddBucketReceiptMasksEndpointAndEscapesDescription](../../internal/cli/storage_add_test.go) · [TestSignatureLikePathNames](../../internal/cli/signature_test.go)

## Limits

- A byte sequence can fail to spell any UTF-8 path. Registration refuses
  such a target before JSON could turn it into a different name. If a
  `du` child (an entry under the requested path) has only raw bytes, its row
  shows one replacement character (�) per invalid byte. Its TSV path is
  `\N`. In JSON, `path` is null and `raw_key` carries the bytes in base64.
  [readTargetOperand](../../internal/cli/resolve.go) · [TestTargetNotUTF8IsAMistake](../../internal/cli/resolve_linux_test.go) · [childPath](../../internal/cli/du.go) · [TestDuRowOfAChildWithoutAPath](../../internal/cli/du_test.go) · [UsageAddress](../../api/v1/spec/api/schemas/UsageAddress.md)
- A command-line argument cannot contain U+0000. That target has no form
  to type. On Windows the CLI omits shell forms and directs the table
  reader to JSON for the exact path.
  [formToType](../../internal/cli/typeas.go) · [noteUntyped](../../internal/cli/typeas.go) · [TestFormToType](../../internal/cli/typeas_test.go)

## Not built

A refresh policy for real Bucket keys containing invalid UTF-8 awaits a
provider example that establishes which bytes a listing actually returns.

## Not checked

The example was run on Linux with Bash. Windows shells, live Bucket
responses and signed addresses stored in the record were not exercised.
