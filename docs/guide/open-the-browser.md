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
A folder's page has tabs under its title: **Inside**, **Patterns**, **Registered paths** and **Overview**. A storage with no inventory in use has no **Patterns**, and a Filesystem without one has no **Overview** either.
Every page opens on **Inside**, a storage's root included.

At a storage's root, its saved views stand above the listing: the first, where it is a list, is drawn as its first path, with that path's description, related paths and the `varve show` command that prints it; the next three are cards that open their views in **Registered paths**, and **All saved views** lists every one in place, each with its note. **Registered paths** names the saved view it shows and says its note above the list. The **Views** menu lists them on every tab, and **Save this view…** there keeps the view on screen as a new one.

**Inside** lists what is directly in the folder. A line above the list says how much of the folder its file-name patterns match, or that a large Bucket folder was not read for them, and opens **Patterns**.
Where an inventory in use sizes the list, it is ordered by size, the largest first, as `varve du` prints it; otherwise by name. Click a heading to change the order.
A Bucket folder of more than 100,000,000 files (5,000,000 on a read-only server), or of more than 1,000,000 entries directly in it (40,000 on a read-only server), is listed by name, a page at a time. A key prefix in it too large to sum for the list shows **not summed**; click **Sum** to sum that one prefix.
With no inventory in use it lists the registered paths below and the folders that lead to them.
There, click **List this folder live** to see one level.
For a Bucket, the provider may charge the owner for LIST requests.

**Patterns** shows what `varve patterns` finds in the folder's file names: each pattern under the folder that holds it, with its size and files, and the files no pattern matches. Click a pattern to see example files and the values that vary.
Where no `varve inventory analyze` stored a large Bucket folder's patterns, the tab says how many objects the folder holds and how to keep its patterns ready. Click **Read anyway (up to 30 seconds)** to read it; a read that stops early describes the first objects by name.

The **Registered** panel shows what the record says of the folder. It is docked at the right of a wide window, where the **Registered** button above it shows and hides it, and sits above the tabs on a narrow one. Until you choose, it arrives hidden at a storage's root and shown on any path under it.
It holds the folder's tags and attributes. Click a tag's value to list the paths with that value.
The folder's description and the paths its attributes name stand under its title, with the `varve show` command that prints the same record. A command shown on a page always prints what is directly under or beside it.
On a folder that is not registered, the panel says so and shows the tags that apply there.
To look at a row without leaving the list, click anywhere but its path to open its **Details**.

## Check it worked

Check that **Inside** shows your folder and its immediate contents.
For an empty folder, look for **No files at this level**.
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

### Show a record without letting it be changed

Use `varve ui --read-only` to show the local record to people who should only read it.
The browser can read the record, and Varve refuses every edit.
The browser marks the server **Read-only**, and offers nothing that would change the record: no Edit, Register, Refresh, saving a view, Add storage or Settings.
A site file can have it show the controls that edit the record, each of which Varve still refuses; see [the server](../concepts/server.md#a-read-only-server-in-the-browser).
It reads no storage live and nothing of this machine for the browser, so a folder's contents come from its storage's inventory in use; an inventory kept in an object store is not read.
What `varve inventory analyze` stored of one, the usage and patterns of its root and registered paths, is still shown.
It does not show cloud accounts, AWS profiles, a machine's own Overview, or where this machine keeps the home and its inventories.
A Filesystem that holds the home still shows the home's path, among its folders and in Varve's own registered paths, so keep a public record's home on a disk that is not one of its Filesystems.
An inventory that was listing when its server stopped stays shown as listing until a server that is not read-only opens the record.
`varve serve --read-only` serves the record to other programs the same way; with `--listen` its listener has a token of its own, not `serve-token` in the home, in a file beside the socket (on Windows, in the system's temporary folder) that Varve removes when it stops. A cleaner of temporary files can remove that file sooner where the socket's folder is under the temporary folder; restart the server for a new token.
A read-only server opens only a record that is already in this release's format, and never changes one to fit.
For a record that a release before 0.5.0 wrote, see [Upgrade a record](upgrade-a-record.md).
If the first command on a new home was cut short, open that home once without `--read-only`.
A home on a read-only mount needs `db/varve.db-wal` and `db/varve.db-shm` beside the record already: SQLite cannot create them there, and cannot open the record without them.
Mount the whole home, not the database file alone, and not from a network share: see [A record in a folder Varve cannot write](known-limits.md#a-record-in-a-folder-varve-cannot-write).
The rules are in [`Server`, *A read-only server*](../../api/v1/spec/api/schemas/Server.md#a-read-only-server).
To publish such a record at a public address, see [Serve the browser behind a proxy](serve-behind-a-proxy.md).
