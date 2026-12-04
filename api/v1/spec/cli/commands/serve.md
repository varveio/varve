# varve serve: rules

- The routes are those of the [HTTP contract](../../../openapi/paths/) under `/api/v1`. HOST must be a loopback address. A request to the TCP listener without `Authorization: Bearer TOKEN` is `UNAUTHORIZED`; one with an `Origin` header, or with a `Host` that is neither the bound address, `localhost` nor an --allowed-host, is `FORBIDDEN`; a route that does not exist is `NOT_FOUND`.

- The default socket is `varveio/varve.sock` under `XDG_RUNTIME_DIR` on Linux when that folder exists, and otherwise `varveio-UID/varve.sock` under the system's temporary folder. The file is `varve.sock` in either. On Windows, --socket takes `npipe:///NAME`, NAME being 1 to 200 ASCII letters, digits, hyphens or underscores, and the default is `npipe:///varveio-` followed by the current account's SID. The pipe is open to its owner alone, and a client refuses a pipe that is not the current account's alone: one another account owns, or one whose DACL lets another account open it.
