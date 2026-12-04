# Server placement and machine scope

With an endpoint, the record's own machine is the server's machine. The same spelling on the client can name another folder on another disk.

## Place an unmapped local path through a server

Through a server, when no path map entry fits a local path, the CLI places it by its disk or refuses it. It never selects a server Filesystem by spelling alone.

1. Find the local mount holding the path, starting at its deepest existing folder. Follow no symbolic link.
2. Check that the path is at or under the mount top as text, comparing whole components. If this fails, refuse the path without reading a marker.
3. If the path passes step 2, read the [marker](../api/addStorage.md#the-marker) `.varveio-fs` at the mount top (`addStorage`).
4. Use the Filesystem whose ID the marker holds if the server's record has it, whichever machine owns it.
5. When the marker identifies that Filesystem, take the path after the mount top and join its components with `/` to get the path inside that Filesystem.

In the Mac firmlink example, `/Users/dana/atlas` lies on `/System/Volumes/Data` outside that mount's textual root, so step 2 refuses it.
The firmlink supplies the internal path under [`FilesystemSettings`](../api/schemas/FilesystemSettings.md). Subtracting a mount top cannot give that path, and the CLI does not derive it from a marker.

## Report a server placement failure

For an unmapped local path through a server, each condition below gives `STORAGE_NOT_FOUND` and the CLI never calls the command's operation.

- The path lies outside its mount top.
- The marker is missing, is a symbolic link or is not a regular file.
- The marker does not hold one ID or the CLI cannot read it.
- The server's record has no Filesystem with that ID.

For every such refusal, the [CLI contract](errors-paths.md#the-unmapped-local-path-steps) gives both ways to identify the disk, `SLUG:path` and `VARVE_PATH_MAP`.
For a bare server storage slug or ID with no matching local entry, append the [storage-root step](targets-forms.md#suggest-the-other-spelling-after-a-refusal) after both steps. Print `to read the storage SLUG:` and the command unless the suggested source or destination is the root of its storage in a relink command.

These placement rules apply to every command taking a TARGET and to `Here:` in `varve status`. On refusal, that line prints `not in a recorded Filesystem`.
A `file://` URI and `machine:/path` each identify the machine and keep their meaning through a server.

## Search under a machine path

For `find` and `search --in`, a machine path names the folder to search under. The CLI does not place it in one Filesystem.
A local path qualifies here when it names a machine path after mapping. A `file://` URI and `machine:/path` also qualify.

Two failures apply to these searches as to every command taking a TARGET. A local path needs a machine in the record, and an unmapped local path through a server must pass the placement checks.

| Condition for these two commands | Search scope or outcome |
|---|---|
| Path on a known machine, explicit, mapped or local without an endpoint | Send the path as it stands in `filter.machine` with the machine ID. The operation finds registered paths at or under it across every Filesystem of that machine ([`MachineScope`](../../openapi/components/schemas/MachineScope.yaml)). |
| Scope on a known machine, no recorded Filesystem holds the path | Return no rows and exit 0, including on a machine with no Filesystem. |
| Local path with no machine yet in the record | Return `STORAGE_NOT_FOUND`. There is no machine to ask. |
| Unmapped local path through a server, path passes the mount-top check and a usable marker identifies a recorded Filesystem | Search under the path in that Filesystem as for `slug:path`. Do not query a machine scope. |
| Unmapped local path through a server, placement fails | Return `STORAGE_NOT_FOUND` under the [server placement rules](#report-a-server-placement-failure). |
