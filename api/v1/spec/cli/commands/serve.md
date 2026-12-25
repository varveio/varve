# varve serve: rules

- The routes are those of the [HTTP contract](../../../openapi/paths/) under `/api/v1`. HOST must be a loopback address. A request to the TCP listener without `Authorization: Bearer TOKEN` is `UNAUTHORIZED`; one with an `Origin` header, or with a `Host` that is neither the bound address, `localhost` nor an --allowed-host, is `FORBIDDEN`; a route that does not exist is `NOT_FOUND`. An --allowed-host with a port is answered with that port. One without a port is answered with the listener's port, port 80, port 443 or no port, as a proxy in front forwards it.

- The default socket is `varveio/varve.sock` under `XDG_RUNTIME_DIR` on Linux when that folder exists, and otherwise `varveio-UID/varve.sock` under the system's temporary folder. The file is `varve.sock` in either. On Windows, --socket takes `npipe:///NAME`, NAME being 1 to 200 ASCII letters, digits, hyphens or underscores, and the default is `npipe:///varveio-` followed by the current account's SID. The pipe is open to its owner alone, and a client refuses a pipe that is not the current account's alone: one another account owns, or one whose DACL lets another account open it.

- With --read-only, the server is read-only (`Server`, *A read-only server* in [spec/api/schemas/Server.md](../../api/schemas/Server.md#a-read-only-server)): it opens the record for reading, creates none, and answers `READ_ONLY` for every operation that is not a read of the record. It refuses a record at any schema version but the one this release writes, an empty one included, and leaves it as it is. It refuses a home that holds no record, exit 1, and creates nothing there. With --listen its TCP listener has a token of its own, made when it starts: Varve neither reads nor writes serve-token in the record's home, writes the new token to a new file `serve-token-` followed by digits that only your account can read, prints that file's path as for any listener, and removes the file when it stops. The file is beside the Unix socket, in its folder, which Varve checks only your account can open; on Windows, whose named pipe has no folder, it is in the system's temporary folder. Where that folder is under the system's temporary folder, as the default socket's is without `XDG_RUNTIME_DIR`, a cleaner of temporary files may remove the file while the server runs: restart the server for a new token. A file already gone when the server stops is not an error. The token of a server that is not read-only is refused, and the read-only token is refused by every other server.

## Imports by address

`--allow-import-from PREFIX` lets clients import a listing by its address in an object store.
PREFIX is `s3://BUCKET`, `gs://BUCKET` or `az://ACCOUNT/CONTAINER`, with or without a key prefix after it.

A client names a listing that sits at PREFIX or under it, by its `location` ([`commitInventory`](../../api/commitInventory.md#what-a-client-may-name)).
The listing stays where it is. The server reads it there with its own credentials, and writes and deletes nothing.
Without the flag, the server accepts no import by address.

Any other PREFIX is a mistake of the command line, exit 2. So is `--allow-import-from` with `--read-only`.
The server does not contact a bucket when it starts.
While PREFIX is inside a Bucket whose [reader](../../api/schemas/Storage.md#reader) is `client`, the server refuses to read there, and so refuses every import from it.
