# Connect to a server

Run Varve commands against a record that someone has made available on a server.

## Before you begin

Get the server's base address and, for a TCP connection, a private copy
of its token file. Use the address as given, without adding `/api/v1`.
If you're starting the server yourself, see [Serve a record](serve-a-record.md).

To try the example, use a fresh [practice record](../concepts/record.md#example).

The setup saves the address for `archive` in that record. It starts a listener
on a free loopback port and saves the listener's address in a new folder.

<!-- example: seed=empty -->
```sh
(umask 077; mkdir serve-launch)
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
varve serve --listen 127.0.0.1:0 2>serve-launch/address & server=$!
until grep -q 'listening on http://' serve-launch/address || ! kill -0 "$server" 2>/dev/null; do sleep 0.1; done
grep -q 'listening on http://' serve-launch/address || { cat serve-launch/address >&2; wait "$server"; }
```

## 1. Point the client at the server

In a second terminal, supply the URL with `--endpoint` and your local
copy of the token with `--token-file`. On the server's machine, you can
use the token file at the path Varve printed when it started. With a
Unix socket or a Windows named pipe, use its `unix://` or `npipe:///`
address and omit the token file.

From another machine, open an SSH tunnel and leave it running. For a
server listening on port 7410 on `devbox`, run
`ssh -N -L 7410:127.0.0.1:7410 devbox`. In another terminal, use
`http://127.0.0.1:7410` with your private token file. If Varve prints a different port, use that number on both
sides of the forward and in the URL.

For the local example, read both values from the startup message. This
sends the token to the loopback listener and reads the record.

<!-- example: second-terminal -->
```console
$ endpoint=$(sed -n 's/^varve: listening on \(http:[^;]*\);.*$/\1/p' serve-launch/address)
$ token_file=$(sed -n 's/^varve: listening on http:.*; token in //p' serve-launch/address)
$ varve status --endpoint "${endpoint:?no server URL}" --token-file "${token_file:?no token file}"
Record:   …/varve-home at http://127.0.0.1:…
…
Record contains 0 Filesystems, 1 Bucket, 1 registered path
…
```

## Check it worked

Match the address after `at` on the `Record:` line to the server you
meant to reach. A read-only server does not say where it keeps its
record, so that line shows the address alone. The counts describe that server's record.

For later commands, pass the same flags or set `VARVE_ENDPOINT` and
`VARVE_TOKEN_FILE` in your shell. See the [environment reference](../reference/environment.md).

If you started the example server, stop it from the first terminal.
Any clients using it will lose their connection.

<!-- example: continue -->
```console
$ kill -INT "$server" && wait "$server"
```

## Next

Set `VARVE_PATH_MAP` when your server sees a folder under a different
path. See [The path map](../concepts/targets.md#the-path-map).

[Use output in scripts](use-output-in-scripts.md)
