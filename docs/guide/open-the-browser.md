# Open the browser

Open a folder from your record and see its contents in the browser.

## Before you begin

Choose a registered folder on a storage with live listing on.
To add your first folder, see [Add a disk](add-a-disk.md).

## 1. Open the record

Run `varve ui` in a terminal on the machine with your record.
It starts a loopback listener and opens the **Record** page in your browser on that machine.
Keep the terminal open while you work.

## 2. Open your folder

Click your folder’s path in the list on the **Record** page.
For a Bucket, the provider may charge the owner for LIST requests.
In **Browse**, click **List this folder live** to see one level.

## Check it worked

Check that **Browse** shows your folder and its immediate contents.
For an empty folder, look for **No contents at this level**.
When you finish, press Ctrl-C in the terminal to stop the server.

## Next

### Open the launch URL yourself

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

To connect from another terminal, see [Serve a record](serve-a-record.md).
