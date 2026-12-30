# Restore the record

Put a backup in place and check that your record and its listings came back.

## Before you begin

Find the backup you want to restore and have `jq` on your path. The
example calls the backup `$HOME/varve-backup`. For how to make it, see
[Back up the record](backup.md).

Restore with the release that wrote the backup. Varve 0.5.0 cannot open the
backup of an earlier release. See [Upgrade a record](upgrade-a-record.md).

For practice, start in an empty folder on a small disk with a POSIX shell.
The setup saves a backup with Dana as owner, then gives the run to Lee.

Use an account with no existing `$HOME/varve-backup`. The listing saves
names and sizes from the whole disk, which may take several minutes.
The private backup includes those names.

<!-- example: seed=empty -->
```sh
unset VARVE_ENDPOINT
export VARVE_HOME="$PWD/practice-record"
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve tag ./lab/runs/42 owner=dana
varve inventory create work
(umask 077; mkdir "$HOME/varve-backup" && cp -RP "$VARVE_HOME/." "$HOME/varve-backup")
varve tag ./lab/runs/42 owner=lee
```

## 1. Stop access to the home

If you are replacing a home, stop `varve serve` and `varve ui` on that
record and let other commands finish. Work from outside that home.

Check that each listing the record keeps `in place` is still at its recorded
location. See [Inventories](../concepts/inventories.md#where-the-files-are).

## 2. Check the copy and put it in place

To restore beside the live record, first run
`export VARVE_HOME="$HOME/varve-restored"` in this shell. Choose an unused
name under an existing folder. For an in-place restore, keep the current home selected.

Edit `storage=work` to name a slug in your backup, or leave it empty as
`storage=`. The block checks the database and opens the selected listing
for that storage, if it has one.

- Allow space and time for a full copy beside the home.
- Replacing a home takes every change since the backup out of the live record for all clients.
- The old home, including private names and any server token, stays beside it with the suffix `.damaged`.
  Delete that copy only after *Check it worked* passes.

<!-- example: continue -->
```sh
(
set -eu
umask 077
unset VARVE_ENDPOINT
home=${VARVE_HOME:-$HOME/.varveio}
backup=$HOME/varve-backup
storage=work
case $home in /*) ;; *) home=./$home ;; esac
while [ "$home" != "${home%/}" ]; do home=${home%/}; done
stop() { printf '%s\n' "$1" >&2; exit 1; }
test -n "$home" || stop 'Choose a record home other than /'
test -s "$backup/db/varve.db" || stop 'Backup db/varve.db is missing or empty'
backup=$(CDPATH= cd -- "$backup" && pwd -P)
if [ -e "$home" ]; then
  folder=$(CDPATH= cd -- "$home" && pwd -P)
else
  test ! -L "$home" || stop 'Record home is a dangling link'
  parent=$(CDPATH= cd -- "$(dirname "$home")" && pwd -P)
  folder=$parent/$(basename "$home")
fi
test "$folder" != / || stop 'Choose a record home other than /'
case $(pwd -P)/ in "$folder/"*) stop 'Run the restore outside the record home' ;; esac
case "$backup/" in "$folder/"*) stop 'Move the backup outside the record home' ;; esac
case "$folder.restoring/" in "$backup/"*) stop 'Choose a restore folder outside the backup' ;; esac
for aside in "$folder.restoring" "$folder.damaged"; do
  if [ -e "$aside" ] || [ -L "$aside" ]; then
    stop "$aside exists: move it aside"
  fi
done
mkdir "$folder.restoring"
cp -RP "$backup/." "$folder.restoring"
export VARVE_HOME="$folder.restoring"
varve inventory list --all
if [ -n "$storage" ]; then
  varve find "$storage:"
  shown=$(varve storage show "$storage" -o json)
  inventory=$(printf '%s\n' "$shown" | jq -r '.inventory_id // empty')
  if [ -n "$inventory" ]; then varve ls "$storage:"; fi
fi
trap 'if [ ! -e "$folder" ] && [ -d "$folder.damaged" ]; then mv "$folder.damaged" "$folder"; fi' EXIT
trap 'exit 1' HUP INT TERM
if [ -e "$folder" ]; then mv "$folder" "$folder.damaged"; fi
mv "$folder.restoring" "$folder"
echo 'restore done'
)
```

## Check it worked

Wait for `restore done`. If the block stops early, see
[Troubleshooting](troubleshooting.md#the-restore-block-stops-without-restore-done).

Read a path you know from the restored record before you start the
server or let other commands use it. This check reads the saved tag
from Dana's run.

<!-- example: continue -->
```console
$ result=$( (unset VARVE_ENDPOINT; varve show ./lab/runs/42 -o json) ) && \
  printf '%s\n' "$result" | jq -r '.tags.owner'
dana
```

Dana's tag confirms that the restore put the earlier record back.

If you practiced, delete `$HOME/varve-backup` and `practice-record.damaged`
after this check passes.

## Next

[Serve a record](serve-a-record.md)
