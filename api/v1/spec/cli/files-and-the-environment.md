# Files and the environment

The record lives in one folder, the home: `~/.varveio`, or the folder
`VARVE_HOME` names. Reading an empty or missing home creates nothing; the
first write creates it. The binary writes inside the home, and outside it
only what a command asks for by name: a marker (`storage write-marker`,
`--write-marker`), the socket of `serve`, and its own standard output.
It makes no request to any network address that a command did not name:
there is no update check and no usage reporting.

`environment` lists every variable the binary itself reads. A flag wins
over its variable. The libraries that read a Bucket read the variables of
their providers (`AWS_…`, `GOOGLE_…`, `AZURE_…`, `BLOB_READ_WRITE_TOKEN` and what those document),
only when a command reads that Bucket.

## Choose a token for an endpoint

The token file and `VARVE_TOKEN` belong to the `http://` or `https://` endpoint named by `VARVE_ENDPOINT`.
An explicit `--token-file` supplies the token for the HTTP or HTTPS endpoint the caller selects.

| Without an explicit token file | Use credentials from the environment? |
|---|---|
| The configured HTTP or HTTPS endpoint is set and selected | Yes, for that endpoint only. |
| An endpoint is configured and `--endpoint` selects a different one | No. Send no token. |
| `VARVE_ENDPOINT` is unset | Only for plain `http://` at a loopback address. |
| The selected endpoint uses a local socket or named pipe | No. |

For example, leave the endpoint variable unset and set `VARVE_TOKEN_FILE`.
Then `varve ls --endpoint https://h:8443` sends no token.
With `varve ls --endpoint https://h:8443 --token-file FILE`, the client sends the token in FILE.

## A token file that cannot be read

The command exits 1 before it connects, with `the file of --token-file cannot be read: REASON`, or `the file of VARVE_TOKEN_FILE …`.
REASON is `no such file`, `permission denied`, `it is a directory`, `it is a symbolic link`, `it is not a regular file`, `it is not the name of a file` or `it does not hold a token`.
The message does not repeat the value, since the token itself may have been typed there.

## Identify the command line to an endpoint

The command line sends `User-Agent: varve/VERSION` with each request to an
endpoint, where VERSION is this build's version without a leading `v`,
such as `varve/0.2.0`. A proxy in front of the server can recognize the
command line by the `varve/` prefix.
