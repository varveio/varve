# Resolving a target

A command that accepts a storage path needs a storage ID and a path inside that
storage. The CLI first classifies the operand, then resolves its identity, then places
a machine path on a Filesystem if needed.

Keep these decisions separate. A failed lookup must never retry an operand as a
different kind of address. [Target grammar](../../internal/cli/target.go) ·
[Resolver](../../internal/cli/resolve.go) ·
[Target scenarios](../../acceptance/scenarios/targets.txtar)

## Classify before lookup

On POSIX, `./run:1` is a native path because its slash precedes its colon. In `run:1`
the first colon introduces a head. An unknown head can produce a hint about a local
file.

It cannot turn into a write to that file. Quoting the operand changes neither
interpretation.
[TestReadTarget](../../internal/cli/target_test.go) ·
[TestRefusedTargetNamesItsOtherSpelling](../../internal/cli/resolve_test.go)

`readOperand` recognizes a URI before splitting on a colon. Windows exempts a drive
letter and accepts a backslash as a separator. A drive-relative path needs that drive's
working directory.

A UNC path needs a server and share. Keep malformed or reserved heads distinct from
legal names missing in the record.

Reject a signed URI, and an address that lost the colon of its scheme, before including
the operand in a diagnostic: once such a word is a path under the working directory, no
printer can tell what to hide. Invalid UTF-8 must
not reach JSON as a different path.
[Target forms](../../api/v1/spec/cli/targets-forms.md) ·
[URI rules](../../api/v1/spec/cli/targets-uris.md) ·
[TestReadTarget](../../internal/cli/target_test.go)

Resolve a head once, then interpret its tail according to the kind found. A Filesystem
tail starts at its root. Refuse a leading slash and drop repeated and trailing slashes.

A Bucket tail preserves key bytes, including repeated and trailing slashes.
A tail without a final slash may still name its key prefix. A read decides, in
[ResolvePath](../../internal/explore/bucket_folder.go), from the record and then the
inventory in use, and the server reads again where those facts changed under it
(`readResolved`). A write takes its path exactly; a CLI command that adds learns the
path with one read first, and one that removes sends the key as typed, through the
helpers in [folder.go](../../internal/cli/folder.go). A live
lookup cannot tell a refused one from an absent key, so a live read keeps the path as typed. See the
[rule](../../api/v1/spec/api/wire-rules.md#a-bucket-path-without-its-final-slash) ·
[the operations' test](../../internal/service/bucket_folder_test.go) ·
[the commands' test](../../internal/cli/folder_test.go).

A machine path must be absolute. A machine alone can scope a query across Filesystems.
See the [qualified target grammar](../../api/v1/spec/cli/targets-forms.md) and
[query scope rules](../../api/v1/spec/cli/targets-scope.md).

## Place the path on the right machine

| Input | Decision |
|---|---|
| Native relative path | Join to the physical working directory. Before a write, inspect the typed components through the last `..`. Refuse a symlink before cleaning would erase it and before the path map or any API call. Stop checking if a component is missing. Surface other inspection failures. This check also protects native PATH and import LOCATION operands. |
| Native path with a path map | Replace the longest prefix of whole components, then interpret the mapped address. A file URI already names the record's own machine. [Path map](../../internal/cli/pathmap.go) · [TestPathMap](../../internal/cli/pathmap_test.go) |
| Known machine path | Consider only Filesystems of that machine. Compare mount and firmlink paths by component depth. Prefer the mount on a tie. For a firmlink, prepend its recorded internal path to the unmatched suffix. A machine-folder query can instead send a machine scope. [TestTraceNamesTheTypedWord, placed by POSIX depth, and TestFindFirmlinkRows](../../internal/cli/resolve_test.go) |
| Unmapped native path through a server | Locate the mount from the deepest existing directory reached without following links. Check the requested path is under the visible top before reading its marker. Recheck the mount identity and resolve the marked Filesystem in the server's record. [LocatePath](../../internal/localfs/place.go) · [TestRemoteNativeTargetRequiresAMapOrMarker](../../internal/cli/resolve_test.go) |

The last check matters even when both machines have identical directory names. A
missing or unknown marker, a changed mount or a suffix outside the top cannot establish
identity. See the [local path rules](../../api/v1/spec/cli/targets-local.md).

## Recover the disk spelling on registration

A new reachable local path goes through `lookAtNewPath` even when the caller skips
refresh. Inspect components from the held root.

Refuse a symlink. At a missing component or another device, stop the spelling check and
keep the remaining text as supplied. A valid registration can precede the folder's
creation. [Path write](../../internal/storage/path_write.go) ·
[TestLookAtPathComponentGrammar and TestLookAtPathRefusesASymbolicLink](../../internal/localfs/look_test.go)

Only look for another spelling when a case-swapped lookup identifies the same entry.
Prefer the exact name, then a matching case-equivalent entry. Otherwise require a
unique name with that identity and recheck the original entry.

Ambiguous hard links or a removed entry leave the supplied spelling intact.
[Spelling lookup](../../internal/localfs/look.go) ·
[TestLookAtPathSpelling and TestLookAtPathKeepsARemovedEntryAsGiven](../../internal/localfs/look_test.go)

## Print an address that resolves back

For a slugless Filesystem, try its machine address. For a child, place each candidate
firmlink or mount spelling again.

A nested mount can change where it lands. Require **both** the original storage ID and
the original relative path. Fall back to the Filesystem ID when needed.
[Address construction](../../internal/cli/address.go) ·
[TestAddressOfAFilesystemWithoutASlug](../../internal/cli/address_test.go)

A Bucket key beginning `//` can turn a slug into an apparent URI scheme. Use the ID if
that concatenation matches the scheme grammar.

A readable table cell can also escape characters that the shell must pass literally.
Keep the machine-readable path intact and use the labeled shell spelling where
available. NUL cannot occur in a shell argument.
[Address display rules](../../api/v1/spec/cli/targets-display.md) ·
[TestFormToType](../../internal/cli/typeas_test.go)
