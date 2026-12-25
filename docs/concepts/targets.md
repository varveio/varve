# Targets

A target is the address you give Varve for a folder, file, object or key
prefix. A local path and an address in the record can name the same place.
The recorded address also works from another machine.

## How it works

- A local path such as `./lab/runs/42` starts at your working folder. An
  absolute path such as `/data/lab/runs/42` starts at the top of the
  machine's directory tree. A bare word such as `work` is a local path.
- A storage address such as `work:lab/runs/42` starts at the storage's
  root. After a Filesystem slug, the path has no leading slash. `work:`
  names the disk's root. See [Storage](storage.md).
- A machine address such as `devbox:/data/lab/runs/42` names an absolute
  path on the machine `devbox`. The path after the colon starts at that
  machine's root.
- A URI such as `s3://example-archive/atlas/2026/` names a path in a Bucket
  you have added. Varve also accepts `gs://` and `az://` addresses. A
  `file://` URI names an absolute path on the record's own machine, or,
  through an endpoint, on the machine `VARVE_MACHINE` names.

Varve normally prints a path as `slug:path`, which you can use as a target
again. A storage ID can stand in for its slug.

A local name containing a colon needs a slash before the colon, as in
`./run:42`. Quotes keep a target with spaces in one argument.

In PowerShell, single quotes keep the spaces inside one argument, as in
`'D:\Work Files\lab\runs\42'` or `'devbox:D:\Work Files\lab\runs\42'`. After a
Filesystem slug, the path inside the disk still uses forward slashes,
as in `'work:Work Files/lab/runs/42'`.

### A key and a prefix

In a Bucket, the spelling after the colon matters to the last character.
`archive:atlas/2026` names the one object with that key. With the final
slash, `archive:atlas/2026/` names the prefix for listing or measuring
what is under it. Each address can have its own registration.

Tools such as Spark print a folder without its slash. When nothing is at
the key `atlas/2026`, no registration and no object in the inventory in use,
and the prefix `atlas/2026/` is registered or listed there, Varve takes
`archive:atlas/2026` as the prefix and prints it with the slash. The HTTP
API's reads do the same and name the path they answered for; its writes take
the path exactly as given. `register`, `edit`, `tag` and `refresh` learn the
path with one read before they write, and `--exact` names the key itself.
`unregister`, `untag` and removals always act on the key as typed, and say
when the folder is what exists. Varve goes by that listing, so it misses an
object made since.
See the [rule](../../api/v1/spec/api/wire-rules.md#a-bucket-path-without-its-final-slash)
and [how the commands follow it](../../api/v1/spec/cli/targets-forms.md#a-bucket-path-without-its-final-slash).

For a Filesystem path, adding a final slash leaves the target the same.
For the rules on spelling and choosing a Filesystem, see the
[target rules](../../api/v1/spec/cli/targets-forms.md#read-the-rest-of-a-qualified-target).

### Letter case

Varve follows the disk on letter case. Windows and a default Mac disk ignore
case, so `lab/data` names the folder `lab/Data`. Varve asks this machine's disk
for each name's spelling and uses it for the inventory, the registration and the printed path.

Varve asks only a disk this machine reads, and only if the disk's marker
matches when the Filesystem requires one. A registration spelled exactly as you
typed wins, so an old spelling still names its own registration after a rename.
The part of a path that is not on the disk keeps your case.

Varve stops at a symbolic link and never follows one. A disk that minds case, as
on Linux, keeps `lab/data` and `lab/Data` apart. For other paths, see
[known limits](../guide/known-limits.md#letter-case-counts-for-a-path-not-on-this-disk).

### The path map

A dev container can see the checkout at a different address from the
host. `VARVE_PATH_MAP` pairs an absolute local folder with the target the
host's record knows. Varve appends the part of the path below that folder
to the target.

Several mappings can share the same variable, separated by commas. Varve
uses the deepest matching folder, comparing whole path components. Without
a match, a command through an endpoint places the local path among the
Filesystems of the machine `VARVE_MACHINE` names, or, without the variable,
needs the disk's marker to place it. See the
[environment reference](../reference/environment.md).

## Example

In this example the host calls the machine `devbox`, with the run
registered under `lab`. The example represents the container's view
with `container/lab`. The setup records the description without measuring
the run.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve machine edit --slug devbox
varve storage add lab --slug work
varve register ./lab/runs/42 --description 'Baseline run' --no-refresh
```

With the map in effect, `show` resolves the container spelling to the
address on `devbox` and returns the description already in the record.
The lookup writes nothing.

<!-- example: continue -->
```console
$ VARVE_PATH_MAP="$PWD/container/lab=devbox:$PWD/lab" varve show ./container/lab/runs/42 -o json | \
  jq -r '.description'
Baseline run
```

## What it does not do

The map changes how the client reads local targets. URI targets, paths
used to add storage and locations used to import listings keep their
own addresses. Varve prints the recorded address in the result.

## Related

- [Targets reference](../reference/topics/targets.md)
- [Register a path](../guide/register-a-path.md)
- [Connect to a server](../guide/connect-to-a-server.md)
