# Open the browser

Run `varve ui` in a terminal on the machine with your record. It starts a loopback listener and opens your browser on that machine.

## 1. Open your folder

On the **Record** page, click your folder's link under **Registered paths**.
To add your first folder, see [Add a disk](add-a-disk.md).

Check that the tab shows the storage you expect. In **Browse**, click **List this folder live** to see one level when live listing is on.
For a Bucket, the provider may charge the owner for LIST requests.

Keep the tab open while you work. The server runs until you press Ctrl-C in the terminal. See [The record](../concepts/record.md).

## 2. Open the launch URL yourself if needed

Use `varve ui --no-open` to print the private launch URL on standard error.
Paste the whole URL, including the part after `#`, into one tab on the same machine.
If the tab refuses the URL, see [Troubleshooting](troubleshooting.md#varve-ui-could-not-connect) and [The server](../concepts/server.md).

### Run the server in the background

To keep using the terminal, create a private folder for the launch URL.
The setup command stops if `ui-launch` already exists.

<!-- example: seed=empty -->
```sh
(umask 077; mkdir ui-launch)
```

Start the listener and copy the URL from `ui-launch/url`. Keep the tab you open with it.

<!-- example: continue -->
```console
$ varve ui --no-open 2>ui-launch/url & ui=$!
$ until grep -q '^http://' ui-launch/url || ! kill -0 "$ui" 2>/dev/null; do sleep 0.1; done
$ grep -m 1 '^http://' ui-launch/url
http://127.0.0.1:…/#bootstrap=…
```

When you finish the background example, interrupt the server and wait for it to exit.

<!-- example: continue -->
```console
$ kill -INT "$ui" && wait "$ui"
```

## Check it worked

The terminal returns to its prompt when the server stops. The browser tab
loses access to the record.

## Next

[Serve a record](serve-a-record.md)
