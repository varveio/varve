# Back up the record

Stop Varve and save a copy of the whole record that you can restore later.

## Before you begin

Have `jq` ready to check the copy. Find the home of the record you want to copy. Varve keeps its record in
`~/.varveio` by default. See [The record](../concepts/record.md).

Copy the whole folder. It holds `db/varve.db`, the `inventories/` folder
for the listings Varve keeps, and `serve-token` if the server created it. The
database alone leaves out the listings. While Varve writes, a copy of the
database file alone can also miss changes still in SQLite's write-ahead log.

The copy leaves out each listing whose `Files kept` line in
`varve inventory show ID` says `in place`. Keep those files at the address
on the `Location` line. See [Inventories](../concepts/inventories.md#where-the-files-are).

Use a small disk for the example. Allow several minutes to save names
from the whole disk, including outside `lab`.
See [List a whole storage](list-a-storage.md).

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve inventory create work
```

## 1. Stop Varve on this record

Let commands using the record finish. In the terminals running `varve ui`
or `varve serve`, press Ctrl-C and wait for the processes to exit. Ask
anyone who uses the record to wait until the copy finishes.

## 2. Copy the whole home

Use a new folder outside the record's home, on a disk with enough space
for the database and listings. The copy contains private names, tags and
any server token. The shell creates the destination with access for you
alone and refuses an existing backup. Copy time depends on the listings.

<!-- example: continue -->
```sh
(
set -eu
umask 077
home=${VARVE_HOME:-$HOME/.varveio}
case $home in /*) ;; *) home=./$home ;; esac
home=$(CDPATH= cd -- "$home" && pwd -P)
backup=$(CDPATH= cd -- "$HOME" && pwd -P)/varve-backup
case "$backup/" in "$home/"*) exit 1 ;; esac
mkdir "$backup"
cp -RP "$home/." "$backup"
test -s "$backup/db/varve.db"
)
```

`pwd -P` finds the folder itself when the home is a symbolic link.
Keep the copy only after all of the commands succeed.

## Check it worked

Open the copy locally and list the inventories you expected to save.
The check reads the copied record and leaves the original alone.
Check it with the release that wrote it. A newer release can refuse the copy, or upgrade it so that the earlier one can no longer open it.

<!-- example: continue -->
```console
$ result=$( (unset VARVE_ENDPOINT; VARVE_HOME="$HOME/varve-backup" varve inventory list work --all -o json) ) && \
  printf '%s\n' "$result" | jq -r '.items[] | [.status, .files_kept] | @tsv'
completed	in_record
```

Here the copy has the completed listing of `work`, with its files.

Before putting the backup away, check that Varve can still read a folder
from its copied listing. The inventory date in this output identifies
the source of the row.

<!-- example: continue -->
```console
$ (unset VARVE_ENDPOINT; VARVE_HOME="$HOME/varve-backup" varve ls ./lab/runs/42)
Inventory as of 2026-12-03 17:12 UTC · 0s ago
NAME     KIND  FILES  ON DISK  MODIFIED  REGISTERED
out.dat  file      1  4.0 KiB  0s ago
```

## Next

- [Restore the record](restore.md)
- [Back up a record that is in use](back-up-a-running-record.md)
