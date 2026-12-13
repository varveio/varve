# Target forms and lookup order

The CLI chooses the first form that fits the typed word. The contents of the record cannot change that choice.

## Choose the target form

The CLI refuses an empty TARGET as a [command-line mistake](errors.md#command-line-mistakes).

1. A word that begins with a scheme (`WORD://`) is a URI. Varve reads `s3`, `gs`, `az` and `file`. Any other scheme is a [command-line mistake](targets-uris.md#recognize-a-scheme). On Windows a drive letter does not introduce a scheme.
2. A word with no `:` or with `/` before its first `:` is a path on this machine. On Windows, a backslash (`\`) before the first colon also qualifies.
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

- `file`, `s3`, `gs` or `az` without `//` after the colon.
- A word shaped like a cloud account ID or an inventory ID.
- A single letter anywhere except on Windows. When nothing follows the colon, print `no storage can be called "HEAD": single letters are reserved for Windows drives`.
- Any other reserved scheme slug, whatever follows the colon. [`Slug`](../api/schemas/Slug.md) lists `varve`, `http`, `https`, `ftp`, `sftp`, `ssh`, `nfs`, `smb`, `hdfs`, `abfs` and `abfss`.

The CLI refuses `http:x` here and `http://example.com/x` under [form 1](#choose-the-target-form). Neither can address a key of a Bucket called `http`.

The reserved list for `HEAD` stays fixed at this release's words. A later minor version refuses a newly reserved word only where a caller gives a slug. See [Stability](stability.md#stability).

The CLI still looks up that `HEAD` normally, so it can name an existing storage with that slug.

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

In a Bucket, `runs/42` is the object with that key and `runs/42/` is the key prefix. A TARGET of a recorded Bucket whose path is not empty and does not end in `/` is that key as typed, with one exception.
When the inventory in use has no object with the key and lists something under the prefix, the TARGET is the prefix: the command runs as if `PATH/` had been typed.
The CLI decides from that inventory as of its listing, so an object made since then does not count. Its output and JSON name the path used, and `--exact` keeps the path as typed.
Over HTTP a path is what the caller sends; only the CLI reads a TARGET this way.

Each command learns which is meant from what it reads ([*Reads that learn which path was meant*](one-command-one-operation.md#reads-that-learn-which-path-was-meant)).

| Command | The TARGET is `PATH/` when |
|---|---|
| `register`, and `edit` or `tag` with a value to set | `PATH` is not registered, `listEntries` of `PATH` from the inventory in use refuses it with the `reason` `not_in_inventory`, and `listEntries` of `PATH/` from it has an entry. |
| `ls`, `du` and `summary`, reading the inventory in use | That inventory has no key `PATH` and lists an entry under `PATH/`. With `--refresh`, the CLI decides before the refresh. |
| `show`, `unregister`, `untag`, `refresh`, and `edit` with removals alone | `PATH` is not registered and `PATH/` is. |

With no inventory in use, and for a live read, the TARGET is the key as typed: a live lookup that is refused or fails cannot be told from a key that is absent.
The root, a path that ends in `/`, a Filesystem's path and an unrecorded Bucket read with `--anonymous` are always as typed. So are the paths of `register -f` and the SRC and DST of `relink`.
With `--exact`, `register`, `edit` and `tag` take the key as typed and read nothing to learn it.
A scope of `find`, `paths`, `search --in` and `status --under` is sent as typed: without its slash it already covers `PATH/` and what is under it ([`PathFilter`](../api/schemas/PathFilter.md#under_path)).

Whether `PATH` is registered is learned in a request of its own before the command's operation. A registration made by another client between the two is not seen.

When `register`, `edit` or `tag` registers such a key as typed without having found it in the inventory in use, and without `--exact`, it prints a note after its other lines: `a folder of a Bucket ends in /: ` and `slug:PATH/` as a TARGET (`note: a folder of a Bucket ends in /: lake:warehouse/events/`).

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
