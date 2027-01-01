# URI targets and signature queries

The CLI recognizes `file`, the scheme of each protocol, `hdfs`, and each protocol alias listed in `Protocol.aliases`. It checks a typed address for a signature before interpreting it.

## Recognize a scheme

A word begins with a scheme when it matches `^[a-z][a-z0-9+.-]*://`. On Windows a single letter before `://` denotes a drive.

Varve reads `file`, the canonical schemes `s3`, `gs`, `az` and `vercel`, the remote Filesystem scheme `hdfs`, and the alias schemes in `Protocol.aliases` (`b2`, `r2`, `t3` and `tigris`). Any other scheme in a TARGET, PATH or LOCATION is a [command-line mistake](errors.md#command-line-mistakes).

For all three operands, the CLI never reads an unsupported scheme as a local path or a slug with a key. The reserved slug list does not decide this test.

The command `varve storage add http://example.com/x` adds nothing and asks nothing. The command `varve show hf://x` asks nothing whatever the record holds, even though `hf` is not reserved.

With or without a recorded Bucket called `hf`, the CLI refuses `hf://x`. It never reads that word as the key `//x`.

## Refuse a signature in a typed address

A provider's signed address for one object carries a credential in its query. Varve reads no storage with it.

Check a word only if it begins with a scheme, in any letter case, or with a [word that cannot be a HEAD](targets-forms.md#look-up-the-head), of two or more letters, and a colon (`s3:/b/k`, which has lost a slash). The operands are TARGET, PATH (the operand of `storage add`, and `--path`), LOCATION and STORAGE.
Check the word as typed, before cleaning, placement, tracing or sending. The check applies whether Varve reads the scheme or not.

1. Undo the word's percent-encoding, however often it was applied, up to eight times. This is for the check alone.
2. A parameter starts after a `?` or `#`, or after an `&` or `;` that comes later than the first of these. Its name ends before its `=`, or where the parameter does.
3. Compare the whole name, ignoring case, with `sig`, `X-Amz-Signature` and `X-Goog-Signature`. A matching name counts whatever its value, including none.
4. For a parameter with an `=`, compare also with every name that begins `X-Amz-` or `X-Goog-`, and with `AWSAccessKeyId`, `GoogleAccessId`, `Key-Pair-Id`, `Signature`, `se`, `sp`, `sv`, `sr`, `token`, `access_token` and `delegation`.

If a name matches, the CLI reports a [command-line mistake](errors.md#command-line-mistakes) with exit 2. Its sentence is `Remove the signature query from the address and try
again.`
It calls no operation and writes nothing.

For a TARGET, a step says how to name a key that really holds such text: `to name a key that holds this text: type STORAGE:KEY, as in archive:report?token=x`.

On this refusal the CLI never prints the word, including in the sentence, a step, `--verbose` output or the JSON error.

| Spelling or source | Treatment |
|---|---|
| `s3://b/report?designature=x` | The parameter name has no exact match. |
| `s3://b/tok/clip&sr=44100.wav` | No `?` or `#` is before the `&`: it is part of the key. |
| `s3://b/report%3Fsig=x` or `s3://b/report#sig=x` | A match: a signed address can be pasted so. |
| `HEAD:REST` or a path | `?` is a name character. To address an object with such a key, type `STORAGE:KEY`, as in `archive:report?sig=x`. |
| A stored name or description containing signature text | Varve prints it as it is in every format. The check applies only to typed addresses. |

## Refuse an address without its colon

An address typed without the colon of its scheme reads as a local path. With the signature check, and for the same operands and the prefix of `serve --allow-import-from`, the CLI refuses the words below. It looks only at a word with a `/` before its first `:`, or with a `/` and no `:`, that does not begin with `./`, `../` or a single `/`.

| Word | Sentence |
|---|---|
| Begins with the name of a scheme, in any letter case (one Varve reads, or `http`, `https`, `ftp`, `sftp`, `ssh`, `nfs`, `smb`, `abfs` or `abfss`), and two or more slashes: `s3//KEY:SECRET@bucket`, `https//host/x` | `"s3//[redacted]" has no colon after its scheme: an address begins s3://[redacted]`, the second scheme in lower case |
| Has `NAME:SECRET@` directly after such a word and one slash, or directly after two slashes anywhere: `s3/KEY:SECRET@bucket`, `data//KEY:SECRET@bucket` | `"s3/[redacted]" may hold a credential, so it is not read as a path` |

NAME has no `/` or `:`. SECRET may have either. All that follows the slashes prints as `[redacted]`.

The refusal is a [command-line mistake](errors.md#command-line-mistakes) with exit 2. It calls no operation. Where the operand can be a local path (a TARGET, a PATH or a LOCATION), a step says how to name a real folder of such a name: `to name a local folder: type it with ./ before it, or its full path`. A word that begins with `//` is already a full path: type it with one `/`.

A word that begins with `NAME:SECRET@`, where NAME can be neither a slug nor an ID (an uppercase key, an email address, `file`), prints as `[redacted]@` and what follows its last `@` in a message that it is not what was asked for or is not there, as in `"[redacted]@bucket" is not a TARGET`. NAME has no space in it, and SECRET is not empty and does not begin with a space: `Contact: alice@example.com` and `at 09:00 @ci` print as typed. Nor is it `//HOST/` and a path: `git+https://example.com/@alice` prints as typed. This is so of every operand, the word of a command, a tag, a flag's value but the [text of a query](errors.md#what-a-message-hides), each side of a `KEY=VALUE`, `VARVE_MACHINE`, `VARVE_PATH_MAP`, a path in the FILE of `register -f`, and the prefix of `--allow-import-from`. A refusal of a LOCATION calls it `the location`. This hides text and refuses nothing more: as a PATH or a LOCATION the word is still a local name, and a folder that is there prints by its path, except in [text relayed from the conversion of a report](output-formats.md#--verbose). A NAME of one letter may be a drive and is not hidden. A scheme before `/`, as in `file:/home/u@h`, is no NAME: such a word prints [as an address does](errors.md#command-line-mistakes).
A PATH or a LOCATION with a `..` after a link, and a path refused through a server as [a path on this machine](errors-paths.md#the-missing-storage-sentence), print so too, in the folder that holds the name.

These rules never refuse or hide a `HEAD:REST` whose `HEAD` can be a slug or an ID, as in `work:a@b`, `archive:report@v2`, `devbox:/mnt/a@b` or `backup:2026@host`.

Outside the first row, they do not cover a mistyped address with no `@` (`KEY:SECRET/path`), one whose head is a valid slug (`minioadmin:SECRET@bucket`, of which a TARGET whose HEAD is not recorded prints the head, and a PATH the whole word), percent-encoded separators, backslashes in place of slashes, a space before the scheme, or a signature in a word read as a local path (`report?X-Amz-Signature=x`), which the signature check does not read.

## Resolve a supported URI target

| URI target after the scheme and signature checks | Path it names |
|---|---|
| `file:///abs/path` | The absolute path on the record's own machine; through a server with `VARVE_MACHINE` naming another machine than the server's own, on that machine ([*Place a local path on the machine VARVE_MACHINE names*](targets-scope.md#place-a-local-path-on-the-machine-varve_machine-names)). The CLI skips the path map. |
| `s3://BUCKET/KEY` or `gs://BUCKET/KEY` | The key `KEY` in the recorded Bucket of that provider with that bucket name. |
| `az://ACCOUNT/CONTAINER/KEY` | The key in the recorded Bucket for that account and container. |
| `vercel://STORE/KEY` | The key in the recorded Vercel Blob store of that ID. |
| `hdfs://NAMESERVICE/PATH` | The path in the recorded HDFS Filesystem of that nameservice. |
| `t3://BUCKET/KEY`, `tigris://BUCKET/KEY`, `b2://BUCKET/KEY` or `r2://BUCKET/KEY` | Expands to `s3://BUCKET/KEY` (preserving literal key bytes without URL decoding or path cleaning) at the alias's canonical endpoint, and matches only a recorded S3 Bucket at that exact endpoint. For non-anonymous commands, pending aliases (`r2://` or bare `b2://`) resolve their endpoint on the reading machine before matching and never match an unrelated endpoint. |

With no recorded match, `du`, `patterns` and `ls` accept `--anonymous` for a one-shot read at the provider's own endpoint, or for an alias whose `Protocol.aliases` entry completes offline with a provider-owned public endpoint (`t3://`, `tigris://`, and `b2://` with `--s3-region`). A `vercel://` URI, a non-public alias (`r2://`) and a pending alias without its required offline option (bare `b2://`) have no such read and are refused without contacting a discovery service or matching an unrelated recorded Bucket. They save no Bucket, registered path, observation or inventory. Other requests return `STORAGE_NOT_FOUND` with the step `varve storage add`.
A single recorded match uses its own settings and must permit live listing.
If the Bucket URI matches several, the CLI returns `INVALID_REQUEST` and lists their slugs. S3 buckets can share a name at different endpoints or in different partitions.

## Address a key beginning with two slashes

A word that begins with a scheme is a URI whatever the record holds. After a Bucket ID, type a key that begins with `//` as it stands, as in `bk_d6jc2u0fctc5g3p2m7hg://x`. The `_` in the ID rules out a scheme, so [form 4](targets-forms.md#choose-the-target-form) applies.

Alternatively, type the Bucket URI, as in `s3://example-archive///x`. The key starts immediately after the one `/` following the bucket name.

A slug containing `_` or beginning with a digit also rules out a scheme. After such a slug, type a key beginning with `//` as usual.
