# Security policy

Varve handles filesystem paths, object keys, storage metadata, tags, and
provider credentials resolved by SDKs. Treat path escape, unintended traversal,
symlink following, unsafe rendering, secret exposure, database corruption, and
destructive behavior as security-sensitive.

## Reporting a vulnerability

Do not open a public issue for a vulnerability. Report it privately through
GitHub's private vulnerability reporting: on the repository's **Security** tab,
choose **Report a vulnerability**
(<https://github.com/varveio/varve/security/advisories/new>). Include:

- the affected commit or version;
- the operating system, and the filesystem or storage provider involved;
- a minimal reproduction;
- the expected and the observed behavior;
- the data that could be exposed, or the damage that could be done.

## Threat model

Varve runs as one account on one machine and keeps one record for it.
It is built to keep safe:

- the record, which a refresh of a registered path other than the root
  leaves as it was when it fails or is canceled before it publishes its
  observations;
- the files and objects Varve measures, other than its own (its marker
  file `.varveio-fs`, what it keeps in the varve home, and a listing a
  command tells it to write) and a listing it is told to import: it
  reads their names and metadata, not their contents, and never deletes,
  moves, copies or modifies them;
- a registered path other than the root, which a live walk of it never
  leaves through `..`, a symbolic link or a path replaced during the
  walk, and which it leaves for no mount on another device; a bind mount
  on the same device is walked as an ordinary folder
  ([known limits](#known-limits));
- credentials, which the record never holds;
- the socket and the `serve-token` file, which give full authority over
  the record.

It defends them against:

- other accounts on the machine: on Linux and macOS the socket and the
  token have mode bits that let only their owner in, and Varve sets a
  writable record to mode `0600` but keeps the mode of a record whose
  owner-write bit you have cleared, though an access control list can
  let another account in
  ([known limits](#known-limits)), and the TCP listener
  answers on a loopback address, for an allow-listed Host, with the token;
- a web page in your browser: the TCP API listener refuses a request with an
  `Origin`, and the browser UI one whose `Origin` does not match its Host;
- a hostile name, object key, tag or storage error, which is data: it
  never leads a walk outside its root, and table output and text errors
  escape it;
- a hostile server answer: the client follows no redirect, sends the
  token to that server's origin alone, removes it from the server's error
  text, and refuses an error body that is over 1 MiB, is not JSON or has
  no `error.code`.

Out of scope: root, or anyone acting as your account on the machine; a
compromised storage provider, credential service or credential helper,
which Varve trusts as the provider's SDK does; and the figures a server
reports, which Varve shows as given. The sections below say what Varve
reads, writes and runs, and the [known limits](#known-limits) where
these defenses fall short.

## What Varve reads

- Varve reads names and storage metadata, not the contents of the files and
  objects it measures, and it does not hash them. The one file on a disk whose
  contents it reads is its own small marker file, `.varveio-fs`, at the top of a
  mount.
- Adding a folder identifies its containing mount as the Filesystem and
  registers the folder. A live measurement of that folder walks its tree.
- Local paths are opened one component at a time, so `..`, a look-alike
  prefix, or a path replaced during the walk cannot lead outside the root.
- Walks do not follow symbolic links. A symlink root, a selected symlink, or a
  selected path reached through a symlink component is refused.
- Walks stop where a different device is mounted below the path, by default.
- Bucket listings use the credentials of the provider's own SDK: the AWS SDK's
  default credential chain for S3, Application Default Credentials for
  Google Cloud Storage, and for Azure a shared access signature from the
  environment, else an account key from it, else Entra ID through the
  Azure SDK's default credential chain. A public Bucket is listed without
  credentials only when the request asks for it. Whose environment it is
  depends on the Bucket's reader ([Readers and the token](#readers-and-the-token)).
- A command that reads a Bucket itself takes an S3 endpoint only from the
  Bucket's settings, never from `AWS_ENDPOINT_URL` or a profile's
  `endpoint_url`, so a Bucket at AWS is not read at an endpoint the
  environment names.

## What Varve writes

- Its record: a SQLite database in the varve home, `~/.varveio` unless
  `VARVE_HOME` names another folder. On Linux and macOS the database is created
  readable by its owner only, in a folder only its owner can open.
- Refreshing a Filesystem or Bucket root starts or joins a managed inventory
  of the whole storage. A machine refresh does this for each of its
  Filesystems. The varve home’s `inventories/` folder keeps every listed
  name or object key, and a copy of every listing a client sends or imports
  from a folder. A listing imported from an address in an object store stays
  there. Until a sent listing is recorded, its files are in `drop-offs/`.
- A marker file, `.varveio-fs`, at the top of a mount, only when a command asks
  for one. It holds the Filesystem's ID and is readable by others.
- Swath's command line built into the executable (`varve swath`) writes a
  listing wherever its own arguments say, as Swath does on its own.

A live measurement of a named path records counts and sizes for registered
paths and discards the names it walks past. Varve does not delete, move, copy, or modify files or
objects in storage. A refresh of a path that is not a root publishes nothing
when it fails or is canceled. A root refresh starts or joins a managed
inventory. A machine refresh attempts this separately for each Filesystem. An
inventory stays in the record as `failed`, `canceled` or `interrupted` when
its listing does not complete, and the inventory changes observations for its
storage only when it completes and is put in use. A refresh never overwrites
the tags and descriptions a user set.

## What Varve runs and listens on

- Varve installs no background service and makes no update check or usage
  report. It connects to the storage a command names, the credential services
  of that storage's provider, and the API service or endpoint it is pointed at.
- Varve runs a child of its own executable to make a managed inventory.
  The provider SDK can run credential helpers named in the user’s AWS or
  Google Cloud configuration, or try the Azure command-line tools for sign-in.
  The separate local `swath` command accepts its own listing options. Varve
  also runs the system’s browser opener when the browser UI starts.
- On Linux and macOS, the API service listens on a Unix socket only its owner
  can use. When asked, it also listens on a loopback TCP address of this
  machine: it refuses any other address, answers only for an allow-listed
  Host, refuses any request with an `Origin`, and requires a bearer token,
  compared in constant time. The token is 32 random bytes kept in the
  `serve-token` file in the varve home, readable by its owner only. Another
  host reaches the record over SSH.
- The token and the socket are full authority over the record and over the
  names and sizes of everything the server's user can read.
- The browser UI (`varve ui`) serves an HTTP listener on a loopback
  address of this machine, `127.0.0.1` by default. It takes another
  address only for a read-only record (`--read-only`) with at least one
  allow-listed Host, speaks plain HTTP there, and expects TLS to end in
  front of it. Its health route answers any Host and says nothing of the
  record. The browser receives a one-time launch token through a private
  file rather than a process argument and exchanges it for a session, which
  every API request then needs. A request whose `Origin` does not match
  its Host is refused, and the UI reaches only an allow-listed part of the API.
  Authentication can be turned off explicitly, and Varve then prints a
  warning: any process that can reach the listener can then do all the UI
  does, which includes listing this machine's mounts, reading the names and
  sizes of what the server's user can read, writing a marker on a Filesystem
  it adds, and reading Buckets with the server's cloud credentials.

## Readers and the token

The server reads the Filesystems of its own machine. A Filesystem of
another machine is read by `varve` run on that machine. A Bucket's
`reader`, who reads it, is `client` or `server`:

- `server`, the default: the server alone reads the Bucket, with its own
  credentials, and refuses a read of it that a client sends. The figures
  come from one place you control. Whoever can send the server a request
  can have it read the Bucket, and a compromised server can read and bill
  every Bucket its credentials reach.
- `client`: only the client that runs each command reads the Bucket, with
  its own credentials, and sends the server what it read. `varve serve`
  refuses every live read and every listing of such a Bucket, and reads no
  imported listing kept inside one. It reads a listing kept in an object store
  with its own credentials, and imports one only from under its
  `--allow-import-from`. When every Bucket is read by the client and no
  imported listing is kept in an object store, give the server no cloud
  credentials. A compromised server without credentials
  cannot read or bill your private Buckets; a public Bucket stays readable
  by anyone, without credentials. Each client needs its own for a private
  Bucket. The figures of the Bucket in the record are those its clients
  send. Choose it with `--reader client`, or run
  `varve serve --default-bucket-reader client` to make it the default.

Three things about a listing that a client sends or imports:

- The client chooses the address that is imported. The server reads there
  with its own credentials and follows no redirect. Allow with
  `--allow-import-from` only a prefix that every client may have it read.
- The handle of a drop-off is a secret among the clients that hold the token
  or can open the socket: any of them that has it can add files to that
  drop-off and commit it. It does not replace the token or the socket: each
  request still needs one of them.
- A `server_folder` drop-off gives a client that runs as the server's account
  direct writes into a folder in the varve home. The server bounds what is
  written there only when it is committed. The folder is made for that account
  alone, and on macOS it is refused when it has an access control list. That
  check does not see a volume mounted with ownership ignored, as external disks
  can be, where macOS reports any caller as the owner, nor a network or FUSE
  volume whose server enforces access lists that macOS does not report.

The `serve-token`, like the socket, has full write scope: its holder can
change any registration, tag or setting, and can send a read or a listing
of any storage a client reads, whose figures the record then shows. The
server checks that what is sent is well formed, not that it is true.
Do not give the token to a sandbox, an agent or a CI job you would not
let change the record; give it a proxy that passes only the requests it
needs.

`VARVE_MACHINE`, like `storage add --machine`, is what the client says:
the server records a disk as of that machine without checking it. A disk
of another machine is read on the client only when its marker at the top of the
mount names it, and nothing stops a token holder from claiming any
machine.

## Credentials and output

Varve's record holds no credential secret: a Bucket can name an AWS profile,
and the provider's SDK resolves the credentials. Keep
credentials out of command-line arguments, records, JSON responses, and logs.

Path values, tags, descriptions, and storage errors are untrusted data. Table and wide
output escape control characters, Unicode format characters, and Unicode
line and paragraph separators. Text errors, warnings and notes use the same
rule. TSV values escape controls and backslashes but preserve format
characters and Unicode separators. JSON preserves the values using JSON
string encoding.

## Known limits

The [known limits](docs/guide/known-limits.md) page of the user guide
lists every limit of this release, with what to do instead. These touch
safety:

- A command that writes the record first makes the record's folder,
  `db` in the varve home, its owner's alone, but leaves a varve home that
  already exists as it is, so another account that can write the varve
  home can replace `db`. A command that only reads a record that is set
  up refuses a `db` that is a symbolic link, but checks neither folder's
  owner or mode; a read that finds an empty database sets it up and makes
  `db` private as a write does. Before changing either folder, check that
  the varve home is your own folder, not a symbolic link, in folders no
  other account can write; then make it private. Only once that succeeds,
  check that its `db` is your own folder and not a symbolic link before
  making it private, since `chmod` follows a symbolic link.
- Varve repairs the mode of the record file it noted before SQLite's
  check, so another process running as the same user that replaces the
  record twice in that instant can have one file checked and another
  file's mode changed. If that process restores the original file under
  the name after the writable open, the replacement can be switched to
  write-ahead logging and migrated, provided it passes the writable
  connection's schema check. On Windows, Varve leaves the file mode as
  found and learns the file's identity late enough that one
  replacement passes the identity comparison and, if it passes the schema
  check, is switched to write-ahead logging and migrated.
- A live disk read without a time limit can wait on a stalled mount.
  With `--max-duration`, `refresh` and `ls --live` stop waiting at the
  deadline for a mount whose top folder does not open. After that, Varve
  checks the time only between reads, so a mount that stops answering
  partway through can still hold the command. Swath asks a listing
  of the whole storage to stop after 10 minutes without progress.
- A SQLite database of another program, placed where the record belongs,
  is refused. When it uses write-ahead logging, carries no application
  ID, has entries in its `-wal` file and no `-shm` file, the check creates
  the `-shm` file before refusing it; the database and its `-wal` file
  stay unchanged.
- A walk notices a mount by its device. A bind mount of another folder of the
  same device has the same device, so a walk goes through it as through an
  ordinary folder.
- Before an inventory of a Filesystem starts, Varve opens its root without
  following a symbolic link and refuses one that is a link. The listing then
  opens the root again by its path, following links, so a root replaced
  between the two is not caught.
- Varve checks the owner and the mode bits of the varve home and of the
  `serve-token` file, not their access control lists. An access control list
  can give another account the token while the mode bits look private;
  checking for one is the operator's job.
- The token proves the client to the TCP listener, not the listener to the
  client. While the API service is down, another account on the machine can
  bind its port and receive the token from a returning client. Use the socket
  unless you trust everyone who can bind that port.
- The client refuses an error answer from a server over 1 MiB, but reads a
  successful answer whole, so a server that sends an endless answer makes it
  use memory until it is stopped. Give `--endpoint` only a varve server you
  trust.
- When an API service ends without removing its socket, for example after a
  crash, the next one removes that stale socket only on Linux. On macOS and
  other Unix systems it refuses to start, naming the socket file,
  `varve.sock`, and the `rm` command that removes it; check that no varve
  server is running before running it.
