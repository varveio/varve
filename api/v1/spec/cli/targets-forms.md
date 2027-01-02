# Target forms and lookup order

The CLI chooses the first form that fits the typed word. The contents of the record cannot change that choice.

## Choose the target form

The CLI refuses an empty TARGET as a [command-line mistake](errors.md#command-line-mistakes).

1. A word that begins with a scheme (`WORD://`) is a URI. Varve reads `s3`, `gs`, `az`, `vercel`, `hdfs`, `file`, and the protocol aliases in `Protocol.aliases` (`b2`, `r2`, `t3` and `tigris`). Any other scheme is a [command-line mistake](targets-uris.md#recognize-a-scheme). On Windows a drive letter does not introduce a scheme.
2. A word with no `:` or with `/` before its first `:` is a path on this machine, unless it is [an address without its colon](targets-uris.md#refuse-an-address-without-its-colon). On Windows, a backslash (`\`) before the first colon also qualifies.
3. On Windows, one letter followed by `:` introduces a path on this machine with its drive.
4. Otherwise, split `HEAD:REST` at the first `:`. `HEAD` names a Filesystem, a Bucket or a machine.

## Resolve ambiguous spellings

A bare word is always a path. For example, `varve show data` names the local folder `./data`, even with a storage called `data`. The storage's root is `data:`.

| Typed word | CLI reading |
|---|---|
| A folder and a storage both called `data` | The bare word names the folder. Use `data:` for the storage. |
| `work:x` with a storage called work and a local file called `work:x` | The CLI reads `x` in `work`. To name the file, write its name with a slash before it, as in `./work:x` or `./a:b`. |
| `work:x` with no `work` in the record | Lookup fails even if the file exists. |
| `c:x` on Windows | The word names a path on drive `c`. No slug is a single letter. |
| A `HEAD` shaped like a Filesystem, Bucket or machine ID | The CLI reads an ID. No slug has the shape of an ID. |
| A machine slug or a storage slug | Machines and storages share their slugs, so only one can match. |
| A cloud account and a storage with the same slug | The operand decides. Only CLOUD_ACCOUNT and `--cloud-account` name a cloud account. |

## Look up the head

1. Read `HEAD` as an ID if it has the prefix `fs_`, `bk_` or `mch_` followed by twenty characters.
2. Otherwise, if the spelling passes the checks below, look up the slug among Filesystems and Buckets first, then among machines. Their shared slugs identify at most one of them.

The CLI refuses the following spellings of `HEAD` as [command-line mistakes](errors.md#command-line-mistakes). None can be a slug.

- `file`, `s3`, `gs`, `az` or `vercel` without `//` after the colon.
- A word shaped like a cloud account ID or an inventory ID.
- A single letter anywhere except on Windows. When nothing follows the colon, print `no storage can be called "HEAD": single letters are reserved for Windows drives`.
- Any of the fixed v1 reserved scheme slugs, whatever follows the colon: `varve`, `http`, `https`, `ftp`, `sftp`, `ssh`, `nfs`, `smb`, `hdfs`, `abfs` and `abfss`. Alias schemes (such as `b2`, `r2`, `t3` and `tigris`) are reserved for new slugs in [`Slug`](../api/schemas/Slug.md), but are not refused as `HEAD` here so existing storages with those slugs continue to resolve.

The CLI refuses `http:x` here and `http://example.com/x` under [form 1](#choose-the-target-form). Neither can address a key of a Bucket called `http`.

A later minor version may reserve another word. It refuses that word where a caller gives a slug. It refuses the word as `HEAD` only when it is the scheme of a protocol that the version adds, as `vercel` is. The ID of a storage or machine with that slug still names it. See [Stability](stability.md#stability).

The CLI still looks up any other newly reserved `HEAD` normally, so it can name an existing storage with that slug.

## Read the rest of a qualified target

In form 4, the meaning of `REST` depends on what `HEAD` names. The two commands that [query a machine](targets-scope.md#search-under-a-machine-path) are `find` and `search --in`.

| Head and condition | Result |
|---|---|
| Filesystem, nothing after the colon | The word names the root, as in `work:`. |
| Filesystem, `REST` begins with `/` | The CLI refuses it with `INVALID_PATH`. The path must be inside the Filesystem. |
| Filesystem, other nonempty path | Join components with `/`, dropping empty components and a final `/`, as in `work:atlas/runs/42`. |
| Bucket | Keep the key or key prefix exactly, including any leading `/`. The paths `runs/42` and `runs/42/` differ. Examples include `archive:atlas/2026/` and `archive:`. A path without its final slash can still [name the key prefix](#a-bucket-path-without-its-final-slash). |
| Machine, nothing after the colon | The word names the machine itself. The two machine queries accept it. Every other command refuses it as it would a relative machine path. |
| Machine, nonempty relative path | The CLI returns `INVALID_PATH`. A machine path must be absolute: `REST` begins with `/`, or with a drive or `\\` on a Windows machine. |
| Machine, absolute `REST`, as in `devbox:/mnt/work/atlas` | Place it as the CLI places a path on this machine (*Placing a machine's path* in [the FilesystemSettings schema](../api/schemas/FilesystemSettings.md)), except for the two machine queries, which search under the path. |
| After the head checks above, no match for `HEAD` | The CLI returns `STORAGE_NOT_FOUND` with `HEAD` in `details.storage`. To name the file, type `./HEAD:REST`. |

For a path-shape refusal, the next step names the other form, for example when someone tries `work:/mnt/…` after seeing `work:atlas`. See the `errors` entry for [`INVALID_PATH` in the CLI contract](../../cli/errors/INVALID_PATH.yaml).
These refusals exit 1, as do all failures that depend on what the record holds.

## A Bucket path without its final slash

In a Bucket, `runs/42` is the object with that key and `runs/42/` is the key prefix.
A TARGET of a recorded Bucket whose path is not empty and does not end in `/` names `PATH/` where the read rule says so ([*A Bucket path without its final slash*](../api/wire-rules.md#a-bucket-path-without-its-final-slash)): where nothing is at the key and the prefix exists.
A command that names `PATH/` names it in its output, its steps and its failures, as if `PATH/` had been typed.

| Commands | How the TARGET is read |
|---|---|
| `ls`, `du`, `patterns`, `show` | The command sends the path as typed to its read, which decides, and names the path the answer names. Its JSON is the operation's answer. |
| `register`, and `edit` or `tag` with a value to set | A write takes its path exactly, so the command first learns which path is meant with one read ([*Reads that learn which path was meant*](one-command-one-operation.md#reads-that-learn-which-path-was-meant)), then sends that path. Its receipt names the path it wrote. `--exact` sends the key as typed and reads nothing to learn it. |
| `refresh` | The same. `--exact` sends the key as typed. |
| `ls`, `du` and `patterns` with `--refresh` | The same read, before the refresh, which takes a Bucket prefix alone. |
| `unregister`, `untag`, and `edit` with removals alone | The command sends the key as typed: a write that removes never acts on `PATH/` when `PATH` was typed. Where `unregister` is refused with `details.folder_path`, it prints the step `to name the folder: ` and the command retyped with the slash. Where `untag` or `edit` finds the key not registered, one read learns whether a read names `PATH/`, and the note says the same step. |

A live read is as typed, as the rule says, and so are the paths of `register -f` and the SRC and DST of `relink`.
Where a live `ls` or `du` finds nothing at such a path, give the step `to read it as a key prefix: ` and the command with the slash and the flags of the read (`varve du --live lake:warehouse/events/`).
A scope of `find`, `paths`, `search --in` and `status --under` is sent as typed: without its slash it already covers `PATH/` and what is under it ([`PathFilter`](../api/schemas/PathFilter.md#under_path)).

When `register`, `edit` or `tag` registers such a key as typed, without `--exact`, and the object is not there, it prints a note after its other lines: `a folder of a Bucket ends in /: ` and `slug:PATH/` as a TARGET (`note: a folder of a Bucket ends in /: lake:warehouse/events/`).
The object is there when the read before the write found it, or the registration's first observation is of an object.

## Suggest the other spelling after a refusal

The CLI never retries a word in another form.
When the word names no storage in its given form and the caller could have meant the other form, the refusal keeps its sentence, steps and exit code.

The CLI appends the command as typed, substituting the other spelling in the cases below. See the `errors` entry for [`STORAGE_NOT_FOUND` in the CLI contract](../../cli/errors/STORAGE_NOT_FOUND.yaml).

For either bare-word refusal, the `errors` entry excludes the suggestion if it would make the SRC or DST of `relink` the root of its storage.

| Typed word and condition | Additional step |
|---|---|
| Bare slug or ID of a recorded Filesystem or Bucket, no local entry of that name and no storage found for its path | Suggest the root, as in `to read the storage archive: varve du archive:`. |
| Bare slug or ID of a recorded Filesystem or Bucket, no local entry of that name, path placed in a recorded Filesystem with any other failure | Append the same step after the existing steps, wherever the working directory is. |
| `HEAD:REST` with unknown `HEAD`, where the whole word names an existing entry relative to the working directory | Suggest the local file, as in `to name the file here: varve show ./run:1`. |

Examples of the second refusal include `work:archive is not registered` and `work has no
inventory in use`.
