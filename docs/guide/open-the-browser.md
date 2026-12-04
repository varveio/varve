# Open the browser

Open your Varve record in a browser and stop the browser server when you finish.

## Before you begin

Use a terminal on the machine with your record and open the browser on
that same machine. See [The record](../concepts/record.md).

For the example, create a private folder to hold the launch URL. The
command stops if `ui-launch` already exists.

<!-- example: seed=empty -->
```sh
(umask 077; mkdir ui-launch)
```

## 1. Start the browser server

Run `varve ui` to open the browser automatically. To open it yourself,
use `--no-open` and copy the URL that Varve prints on standard error.

Varve starts a loopback listener in a moment and keeps it running until
you stop it. The background example sends the private launch URL to
`ui-launch/url`.

<!-- example: continue -->
```console
$ varve ui --no-open 2>ui-launch/url & ui=$!
$ until grep -q '^http://' ui-launch/url || ! kill -0 "$ui" 2>/dev/null; do sleep 0.1; done
$ cat ui-launch/url
http://127.0.0.1:…/#bootstrap=…
```

## 2. Open the launch URL

Paste the whole URL, including the part after `#`, into one tab. Keep
that tab open while you work. See [The server](../concepts/server.md).

Check that the tab shows the storage you expect. If the tab refuses the
launch URL, see [Troubleshooting](troubleshooting.md#varve-ui-could-not-connect).

## 3. Stop the browser server

When you're finished, press Ctrl-C if you ran Varve in the foreground.
For the background example, interrupt the server and wait for it to exit.

<!-- example: continue -->
```console
$ kill -INT "$ui" && wait "$ui"
```

## Check it worked

The terminal returns to its prompt when the server stops. The browser tab
loses access to the record.

## Next

[Serve a record](serve-a-record.md)
