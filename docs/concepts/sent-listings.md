# Listings sent to a server

A command that holds a listing sends its files to the server. The server
checks them and keeps its own copy in the record. So a listing can come from
a machine or a Bucket that the server cannot read.

## How it works

These commands send a listing:

- `varve inventory import` of a folder.
- `varve inventory create`, and `varve refresh` of a root, for storage the
  client reads. That is a disk of another machine, or a Bucket whose
  [reader](storage.md#readers) is `client`.
- `varve machine refresh` for the machine that `VARVE_MACHINE` names.

Each command waits until the server has recorded the listing. If you interrupt
it, run it again. An interrupted listing is not recorded, unless the server had
already checked it.

### How the files travel

The files go to a temporary place on the server. The server deletes them once
the listing is recorded. If it never is, the place expires after 24 hours, and
the server deletes the files when cleanup next runs. There are two ways to put
them there.

| Way | How the files get there | Largest listing | When Varve uses it |
| --- | --- | --- | --- |
| `upload` | In requests to the server | 1 GiB | Through a server, for any listing within that size |
| `server_folder` | The command writes them into a folder that the server made in the record's home | 64 GiB | Without a server, and for a larger listing at the server's socket or named pipe |

The size is that of the listing's own files, not of the storage it lists.

To choose the way yourself, set `VARVE_DROP_OFF_KIND` to `upload` or
`server_folder`. Varve then uses no other way. `server_folder` works only on
the server's machine, under the account that runs the server. While
`VARVE_MACHINE` names another machine, Varve uses it only when you choose it.
See [the exact choice](../../api/v1/spec/cli/sending-a-listing.md#choose-how-the-files-travel).

Without a server, the command does the same work itself. The import of a folder
is a copy there too.

## Example

On `sandbox`, `varve inventory create scratch` lists a disk that the server
cannot read. The listing's files take 300 MiB, so the command uploads them.

On `devbox`, Dana imports a folder that holds a 5 GiB listing. Through the
server's `http://` address the import stops, because an upload takes at most
1 GiB. Through the server's socket it succeeds.

## What it does not do

Varve sends no listing that is at a cloud address. The server reads it there
([Import a listing](../guide/import-a-listing.md#2-record-the-listing)).

The server checks that a listing is well formed and is of the storage you name.
It cannot check that the listing is true
([Security policy](../../SECURITY.md#readers-and-the-token)).

## Related

- [Inventories](inventories.md)
- [Add a disk of another machine](../guide/add-a-disk-of-another-machine.md)
- [A listing over 1 GiB made on another machine](../guide/known-limits.md#a-listing-over-1-gib-made-on-another-machine)
