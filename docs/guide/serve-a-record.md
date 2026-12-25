# Serve a record

Start a server so another terminal or program can use your Varve record.

## Before you begin

Start on the machine with the record you want to serve, in a terminal
that uses that record. See [The record](../concepts/record.md).

Have `curl` and `jq` ready for the API check. In the example, run the
commands from a folder where you can create `serve-launch`.

<!-- example: seed=empty -->
```sh
(umask 077; mkdir serve-launch)
```

## 1. Start the server

Use `varve serve` for a local socket. The example also opens a free
loopback port and runs in the background.

- Anyone with the TCP token can read and change the whole record.
- A Bucket added through this server is read by the server, with the server's credentials. Start the server with `--default-bucket-reader client` to have each command read new Buckets with its own instead. On your own Bucket, you pay for the LIST requests. See [Readers](../concepts/storage.md#readers).
- The token survives restarts and goes into whole-home backups. To revoke it, stop the server, delete its `serve-token` and restart.

<!-- example: continue -->
```console
$ varve serve --listen 127.0.0.1:0 2>serve-launch/address & server=$!
$ until grep -q 'listening on http://' serve-launch/address || ! kill -0 "$server" 2>/dev/null; do sleep 0.1; done
$ cat serve-launch/address
varve: listening on …/varve.sock
varve: listening on http://127.0.0.1:…; token in …/serve-token
```

The first line gives the socket path. On Windows, start
`varve serve --socket npipe:///varve-demo --listen 127.0.0.1:0` in
PowerShell and use the printed pipe URL in a second window.

The next line gives the TCP address and where to find its token. From another machine, forward the printed port
over SSH. [Connect to a server](connect-to-a-server.md).

## Check it worked

Use the exact TCP address and token file from the startup message.

This API call reads the record once. It sends the token to the local
listener and prints the server name.

<!-- example: continue -->
```console
$ endpoint=$(sed -n 's/^varve: listening on \(http:[^;]*\);.*$/\1/p' serve-launch/address)
$ token_file=$(sed -n 's/^varve: listening on http:.*; token in //p' serve-launch/address)
$ token=$(cat "${token_file:?no token file}")
$ response=$(printf 'Authorization: Bearer %s\n' "$token" | curl -fsS --header @- "${endpoint:?no server URL}/api/v1/record")
$ printf '%s\n' "$response" | jq -r '.server.name'
varve
```

The `varve` line confirms that the listener answered. For the request
and response, see the [HTTP API reference](../reference/api.md#getrecord).

Press Ctrl-C in the terminal to stop a foreground server. In the
example, interrupt the background process after the check. Either way,
connected clients lose access when it stops.

<!-- example: continue -->
```console
$ kill -INT "$server" && wait "$server"
```

## Next

- [Connect to a server](connect-to-a-server.md)
- [Import a listing](import-a-listing.md#2-record-the-listing) by its cloud address through this server
