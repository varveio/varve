# Troubleshooting

Start with the error, warning or note on standard error. Replace words
such as `SLUG` in a suggested command with your own values. Add `--verbose`
to trace Varve's requests to its own API, including which record it uses.
See [Errors](../reference/errors.md).

## warning: the listing is not complete

> `warning: the listing is not complete`

A listing can leave out folders the listing account cannot read. You also
see this warning when you ask for totals above the scope of an imported
listing. For the sign beside a figure, see
[Size and space on disk](../concepts/sizes.md).

If a live `du` or `patterns` reached its time limit, allow longer or choose a smaller folder.
For a saved listing, check `Coverage` in `varve inventory show ID`. Get read access before you
[list again](list-a-storage.md), or browse within the imported scope.

## … is not covered by the inventory in use

> `TARGET is not covered by the inventory in use (scope: SLUG:PREFIX)`

The listing covers another part of the storage. The error does not mean the path is missing.

With live listing on, rerun `ls`, `du` or `patterns` with `--live` on your own disk or a [supported Bucket](see-sizes.md#buckets-you-can-read-live).
The Bucket owner may pay for the LIST requests.

To stay within the listing, browse the folder or prefix named in the error. For wider offline coverage, [switch to a whole-storage inventory](switch-inventories.md).
See [INVENTORY_NOT_USABLE](../reference/errors.md#inventory_not_usable).

## note: 1 registered path here was measured after this inventory

Here `out.dat` was created and registered after the listing. The table from
`varve find fx:lab/runs/42 --group-by owner` uses that listing and prints:

```text
note: 1 registered path here was measured after this inventory (out.dat); it does not have its newer figure
  for the newer figure: varve show fx:lab/runs/42/out.dat
  to list fx again: varve inventory create fx
```

For that folder address, grouped `find`, `ls` and `du` all name the file relative to the folder.
Grouped `find` prints the full address with no target or with `.` as the target in that folder.

Use the suggested `show` command for the file's newer measurement. To update
the table, [list the storage again](list-a-storage.md).

## … cannot be resumed

> `INVENTORY_ID cannot be resumed: its files are gone`

The saved files may be gone, or you may have chosen an inventory that
has already completed. After Ctrl-C, look for the interrupted listing in
`varve inventory list SLUG`. A listing on a server can keep running after
you stop waiting.

If the interrupted listing cannot resume, start a new one through
[List a whole storage](list-a-storage.md).

## archive is not read live

Plain `ls`, `du` and `patterns` report this on a Bucket or reachable local disk when live listing is off and no inventory is in use.
Enable live listing or put a saved listing in use.

Varve refuses `ls --live` before it sends any requests to a Bucket whose
live listing is off. To try the refusal in an empty record, add the
example Bucket. Varve records its address without contacting the provider.

<!-- example: seed=empty -->
```sh
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive --no-live-listing
```

The following read stops at the recorded setting and writes nothing.

<!-- example: continue exit=1 -->
```console
$ varve ls archive: --live
stderr> error: archive is not read live
stderr>   to read it from its inventory: leave out --live
stderr>   to allow live reads: varve storage edit archive --live-listing
```

Use the first suggestion if you have a listing in use. If you need to
read the Bucket now, see [Change a storage's settings](change-storage-settings.md)
and the [ls reference](../reference/cli/ls.md).

## the listing of archive failed

> `the listing of archive failed: access was denied or credentials were unavailable, so give the Varve server (or the command when no server is used) credentials that can list this bucket or list it anonymously if the bucket allows public listing.`

If an anonymous listing failed with an access error, check the Bucket's
region and endpoint with `varve storage show archive`.

If the Bucket permits public listing, retry with `--anonymous`.
If it requires credentials, use the provider setup in [Add a bucket](add-a-bucket.md).
The verbose trace covers Varve's API calls and leaves out the provider's response.

## the report could not be converted

> `the listing of archive failed: the report could not be converted; the lister's log on the server's machine may say why`

The server could not convert a [report](import-a-report.md), and does not send you the cause.
Find the failed import's ID with `varve inventory list archive`, then its `Location` and `Attempt` with `varve inventory show ID`.

On the server's machine, read the file at that location with `.ATTEMPT.log` after it, such as `…/inv_dcqd07h53gtleilqohl0.1.log` for attempt 1.
The log can name the report's file and line at fault.

A listing that failed `for an unknown reason` has its log at the same place.

## The bucket is in another region

> `error: archive cannot be reached: the bucket is in another region (eu-west-1)`

S3 reported a different region from the one you recorded. Run `varve storage edit archive --s3-region eu-west-1` and retry the live read or inventory.
For a one-shot public read, Varve tries the region S3 reports. If discovery fails, retry the read with `--anonymous --s3-region REGION`.
If the recorded Bucket’s message gives no region, repeat your original `storage add` with `--lookup-location` to check the recorded location.

## The provider could not be reached over HTTPS

> `archive cannot be reached: the provider could not be reached`

On an `https://` endpoint, Varve may not trust the store's certificate.
This is usual when a private certificate authority signed it. The message
does not name the certificate, and `inventory create` ends as `interrupted`.

Set `AWS_CA_BUNDLE` to the authority's certificate file for the command, or
for the server that runs it, and repeat the read. Then continue an
interrupted listing with `varve inventory resume ID`. Otherwise check the
endpoint and port in `varve storage show archive`.

See [Trust a private certificate authority](add-an-s3-compatible-bucket.md#2-trust-a-private-certificate-authority).

## bucket children producer is unavailable

> `error: bucket children producer is unavailable`

On a live S3 read, this can mean the endpoint rejected the listing request without giving Varve a more specific reason.
Check the endpoint and region in `varve storage show archive`. Some S3-compatible services reject an unsupported listing parameter or report a signing-region mismatch only in the response body.

Repeat your original `storage add` with `--lookup-location` to check the region.
Run the failed command with `-v` to see which Varve API request failed. The trace omits the provider’s response.

## Not in use because:

> `Not in use because:  the inventory could not be put in use`

A Swath listing of file names alone has no sizes Varve can use. The import
can record it without putting it in use. Make a new listing with Swath's
`stat` metadata and keep it to one filesystem, then import it.

`the listing ended before it covered the storage` means that the listing or
report says it lacks entries. Varve keeps it, and does not read the storage
from it. Import a complete one.

For a completed whole-storage listing, `inventory create` prints the reason
after `was not put in use:`. Inspect that ID with `varve inventory show ID`.
See
[Import a listing](import-a-listing.md) and the
[inventory import reference](../reference/cli/inventory-import.md).

## the inventory could not be put in use

> `INVENTORY_ID was not put in use: the inventory could not be put in use`

> `INVENTORY_ID cannot be put in use: its listing cannot be used as it is`

An S3 Inventory report can give no size for an object that you registered by its exact key.
Varve keeps that inventory and does not put it in use.

Add Size to the S3 Inventory configuration and import the next report.
Or unregister the object, register its folder instead, and run `varve inventory use INVENTORY_ID`.

For other causes, see [Not in use because:](#not-in-use-because).

## Varve UI could not connect

> `This UI session is not authorized. Restart varve ui and use its launch URL.`

The new tab has no session. Return to the tab that already works. To use
the new tab, open a launch URL that is still unused and has not expired.

If you need a new URL, restarting `varve ui` ends the sessions from that
run. See [Open the browser](open-the-browser.md) and
[The server](../concepts/server.md).

## warning: the marker was not written

> `warning: the marker was not written:`

With `storage add --write-marker`, the disk can be in the record even
though Varve could not write its marker. If you use exFAT or vfat, mount
the disk for your own account and remove group and other write access
in the mount options. Then follow [Mark a disk](mark-a-disk.md) to write
the marker.

See [MARKER_CONFLICT](../reference/errors.md#marker_conflict).

## --endpoint-url is not an endpoint

> `--endpoint-url is not an endpoint: bucket endpoint names a link-local, unspecified or instance metadata address`

Use the service's supported HTTPS endpoint. If you run the service, check
that its address is in the form the reference accepts. See
[Add a bucket at an S3-compatible store](add-an-s3-compatible-bucket.md)
and the [storage add reference](../reference/cli/storage-add.md).

## no such path in this inventory

> `no such path in this inventory: archive:runs`

Without its final slash, `varve du archive:runs` looks up the object key `runs`.
When nothing is at that key, Varve reads the prefix `runs/` instead, and reports this error only if the prefix is neither registered nor in the inventory.
Check the spelling with `varve ls archive:`.

With `--live` or `--anonymous`, or for a Bucket with no inventory, Varve reads the path as you typed it.
It says `no such path in this Bucket` even when keys begin with `runs/`. Type the slash: `varve du archive:runs/ --live`.

If an object with the exact key exists, a `HeadObject` 403 due to missing `s3:GetObject` produces the same error.
With permission, `du` reports that the target is a file. See [Add a bucket](add-a-bucket.md).

## Varve cannot list …

> `Varve cannot list SLUG: its storage account does not say whether its namespace is flat or hierarchical`

Live `ls` can list blobs with Storage Blob Data Reader or a SAS with list permission (`l`).
Live `du`, live `patterns` and `inventory create` also need to know whether the account's namespace is flat or hierarchical (Data Lake Storage Gen2).

Authorize Get Account Information. With Entra ID, ask for a custom role with `Microsoft.Storage/storageAccounts/blobServices/getInfo/action` in addition to Storage Blob Data Reader.
With SAS, use an account SAS that permits the call.

Varve can also establish the namespace through Data Lake Filesystem Get Properties.
We have not verified the permissions for that fallback against a real account.
If you know that the account is flat, run `varve storage edit SLUG --azure-assume-flat`.

If you already have a usable listing, see [Import a listing](import-a-listing.md).
See [STORAGE_NOT_LISTABLE](../reference/errors.md#storage_not_listable).

## note: 1 path cannot be typed as printed

> `note: 1 path cannot be typed as printed; -o wide has the form to type`

A path containing a character such as a tab can appear with `\u{9}` in
the table. Rerun the read with `-o wide` and copy the shell word from
`TYPE AS` when available. On Windows, paste a printed command into
PowerShell.

For scripts, get the path value from JSON. See
[Use output in scripts](use-output-in-scripts.md) and
[Output formats](../reference/output-formats.md).

## … is a symbolic link, which is never registered or followed

> `is a symbolic link, which is never registered or followed`

Varve can also refuse a write when `..` comes after a symbolic link or
a folder it cannot check. Type the real folder or file you mean, using a
path that goes through neither the link nor the ambiguous `..`. See
[Targets](../concepts/targets.md) and the
[target rules](../../api/v1/spec/cli/targets-local.md#check-a-typed-path-before-a-write).

On macOS, `/tmp` is a link to `/private/tmp`. So `varve inventory import work /tmp/listing`
reports `/tmp/listing cannot be read: not a folder, or a link to one`.
Import `/private/tmp/listing` instead.

## store is busy

> `store is busy`

Another writer can hold the record open for a change. Give concurrent
writers one shared server to use. See [Serve a record](serve-a-record.md).

If repeating the write is safe, retry once the other writer finishes.
For a batch run without `--atomic`, check its per-item results and retry
only the failed items.

## the record cannot be written

> `the record cannot be written: it was opened only for reading, or its file is read-only`

Check that the server's account can write the database. After you restore
write access, restart `varve serve` to reopen the record. A restart
disconnects clients until the server comes back.

See [Serve a record](serve-a-record.md) and the
[serve reference](../reference/cli/serve.md).

## … wrote this record

> `PATH: a Varve 0.4 release candidate wrote this record (schema version N). Convert it before you open it with this release`

> `PATH: Varve 0.3.0 or earlier wrote this record (schema version N), and it cannot be converted.`

> `PATH: a development build of Varve wrote this record, before its format was final`

Varve 0.5.0 changed the format of the record, and leaves an older record unchanged.
You can convert the record of a release candidate. For the others, create a new record.
[Upgrade a record](upgrade-a-record.md).

## The restore block stops without `restore done`

The restore block prints a message when a check fails.

- `Backup db/varve.db is missing or empty` — select a complete backup.
- `Choose a record home other than /` — set `VARVE_HOME` to the intended folder.
- `Record home is a dangling link` — restore the link's destination or choose a new home.
- `Run the restore outside the record home` — change your working directory.
- `Move the backup outside the record home` or `Choose a restore folder outside the backup` — use separate folders.
- `exists: move it aside` — inspect the named folder before moving it. It may hold your old record.

If the final move failed and the home is missing, move its `.damaged` copy
back first. [Restore the record](restore.md).

## stale Unix socket left in place

> `stale Unix socket left in place`

On macOS and other non-Linux Unix systems, a crashed server can leave a
socket that stops the next server from starting. Check that no Varve
server uses that socket. Then remove only the socket named in the error
and start the server again. See [Serve a record](serve-a-record.md) and
the [serve reference](../reference/cli/serve.md).

## Remove the signature query from the address and try again.

Varve refuses a signed address before it contacts the provider or
changes the record. This address uses a dummy signature.

<!-- example: continue exit=2 -->
```console
$ varve register 's3://example-archive/runs/42/out.dat?X-Amz-Signature=example'
stderr> error: Remove the signature query from the address and try again.
stderr>   to name a key that holds this text: type STORAGE:KEY, as in archive:report?token=x
stderr>   see: varve register --help
```

The same goes for one pasted with `#` or an encoded `?` (`%3F`), and for a token
in the query. Remove the signing query and try the plain address. If the query text is
part of the real object key, use `SLUG:KEY` as described in
[Targets](../concepts/targets.md). Keep signed addresses already saved in
descriptions out of shared logs.

## Adding a Bucket worked, but the first read fails

> `archive cannot be reached: access was denied or credentials were unavailable. Check the bucket policy and the credentials available to the Varve server (or the command when no server is used).`

Adding a Bucket normally checks no credentials. Plain `ls`, `du` and `patterns` read it live when live listing is on and no inventory is in use.

Anonymous reads report `archive cannot be reached: anonymous listing was denied, so check that this bucket allows public listing.`
Check the saved address and region with `varve storage show archive`.

For signed reads, configure credentials where Varve runs. Test one prefix with `varve ls archive:runs/ --live --limit 1`. The Bucket owner pays for LIST requests.

A refused `storage add --lookup-location` names the Bucket ID. Both S3 and GCS honor `--anonymous`. To supply the location yourself, see [Add a bucket](add-a-bucket.md).

## The inventory in use cannot be read

> `the inventory in use for work cannot be read (ID): its listing is gone, was replaced or cannot be opened`

Look at `Files kept` and `Location` in `varve inventory show ID`. If the files
are kept `in place`, put the original listing back at that location with all its
parts. Check that the server's account can read them.
Alternatively, [switch to another completed listing](switch-inventories.md).

On Windows, Varve cannot make a new folder's name last through a loss of power,
so a listing committed just before one can be missing afterwards while the
record still names it; send it again.

If its listing ended early or could not read every entry, list the storage again
or switch to a complete one.

With live listing on, use `--live` with `ls`, `du` or `patterns` on a reachable local disk or [supported Bucket](see-sizes.md#buckets-you-can-read-live).
The provider may charge the Bucket owner for LIST requests.

## The storage has no inventory in use

> `work has no inventory in use`

When live listing is off, refreshing a registered path below the root of a disk or Bucket needs an inventory in use.
If you already have a listing, find its ID with `varve inventory list work`.
Selecting it restores inventory reads for all clients. [Switch the inventory in use](switch-inventories.md).

## The server asks for a token

> `the server at URL needs a token`

The TCP listener received no token. Give the client a private copy of the
server's current `serve-token` with `--token-file FILE`. [Connect to a server](connect-to-a-server.md).

## The client refuses plain HTTP to another machine

> `http://devbox:7410 is plain http to another machine; --allow-http-host HOST allows it`

Open an SSH tunnel to the server's loopback port. Use the forwarded
loopback address on your own machine. [Connect to a server](connect-to-a-server.md).

## A second server cannot start

> `error: serve local API: "varve service is already running on /run/user/1000/varve.sock; to serve another record, use --socket PATH"`

Another server owns the socket, which the error names. Use it if it
serves the record you need, or serve another record with `--socket PATH`.
To replace it, stop it in its original terminal first; connected clients
lose access until the new server starts. [Serve a record](serve-a-record.md).

## note: … entries could not be read (permission denied)

> `note: 58 entries could not be read (permission denied)`

A refresh of a folder you have not registered saved what it could read.
The figures leave out whatever those entries hold, so the folder and the
folders above it may be larger. Varve does not name the entries.

To find them on a local disk, run `find FOLDER -xdev -print >/dev/null`
as the same user. It reports each path it cannot visit.

On macOS, privacy protection is a likely cause in a home folder. It keeps
folders such as `~/Library/Mail` closed to a program without Full Disk
Access, even for their owner. A permission error alone does not prove it.
Give Full Disk Access to your terminal, or to the program that runs
`varve serve`, in System Settings > Privacy & Security. Then refresh
again. Otherwise check the folder's permissions.

## The scheduled refresh could not read the path in full

> `TARGET could not be read in full; nothing was written`

A job with `--require-full` exits with 1 and reports `INCOMPLETE_COVERAGE`
in JSON. The previous figures still apply. Check that the job's account
can read the folder. If the job hit its time or entry limit, raise that
limit and retry. [Refresh on a schedule](refresh-on-a-schedule.md).
