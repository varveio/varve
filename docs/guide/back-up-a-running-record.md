# Back up a record that is in use

Copy your record and its listings while `varve serve` keeps running.

## Before you begin

Work on the server's machine with `jq` and SQLite 3.37 or later.
Check the version with `sqlite3 --version`. Allow room outside the record's home
for a new private backup. [Back up the record](backup.md).

To try the example, use a small disk and a fresh [practice record](../concepts/record.md#example).

Allow several minutes for the setup to list file names across the disk
and start a local server. See [List a whole storage](list-a-storage.md).

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve inventory create work
(umask 077; mkdir serve-launch)
varve serve --listen 127.0.0.1:0 2>serve-launch/address & server=$!
until grep -q 'listening on http://' serve-launch/address || ! kill -0 "$server" 2>/dev/null; do sleep 0.1; done
grep -q 'listening on http://' serve-launch/address || { cat serve-launch/address >&2; wait "$server"; }
```

## 1. Pause changes to listings

Until the copy finishes, ask everyone to pause inventory changes,
storage removals and refreshes, including scheduled runs. Even a refresh
below the root can change a listing. See [Refresh](../concepts/refresh.md).

Clients can still read the record and edit tags. To include a particular
edit, finish it before starting the database copy.

Check for listings already under way. This command reads the local
record and counts listings that are waiting, running or stopping.

<!-- example: continue -->
```console
$ result=$( (unset VARVE_ENDPOINT; varve inventory list --all --status pending --status running --status cancelling -o json) ) && \
  printf '%s\n' "$result" | jq '.items | length'
0
```

Wait until the check prints `0`.

## 2. Back up the database and copy the listings

- SQLite copies committed changes, including those still in the write-ahead log.
- The new private folder contains the listings and any server token. The shell refuses an existing destination.
- Keep changes to listings paused until copying finishes. Large listings may take several minutes.

<!-- example: continue -->
```sh
(
set -eu
umask 077
stop() { printf '%s\n' "$1" >&2; exit 1; }
home=${VARVE_HOME:-$HOME/.varveio}
case $home in /*) ;; *) home=./$home ;; esac
home=$(CDPATH= cd -- "$home" && pwd -P)
backup=$(CDPATH= cd -- "$HOME" && pwd -P)/varve-backup
case "$backup/" in "$home/"*) stop 'Choose a backup outside the record home' ;; esac
test -s "$home/db/varve.db" || stop 'Record db/varve.db is missing or empty'
mkdir "$backup" "$backup/db"
(CDPATH= cd -- "$backup" && sqlite3 "$home/db/varve.db" '.backup db/varve.db')
if [ -d "$home/inventories" ]; then cp -RP "$home/inventories" "$backup/"; fi
if [ -f "$home/serve-token" ]; then cp "$home/serve-token" "$backup/"; fi
)
```

## Check it worked

Run SQLite's integrity check on the copy. This reads the copied database
and may take time on a large record.

<!-- example: continue -->
```console
$ sqlite3 -readonly "$HOME/varve-backup/db/varve.db" 'PRAGMA integrity_check'
ok
```

The `ok` line confirms SQLite can read the copy. Verify the record and
its listings when you restore it. If you started the example server,
stop it when you finish. Its clients will lose their connection.

<!-- example: continue -->
```console
$ kill -INT "$server" && wait "$server"
```

## Next

[Restore the record](restore.md)
