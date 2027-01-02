# Upgrade a record

Carry a record that an earlier Varve release wrote to Varve 0.5.0.

Varve 0.5.0 keeps the record in a new format, and refuses an older record without changing it.
What you can do depends on the release that wrote the record:

| Written by | What to do |
| --- | --- |
| A 0.4.0 release candidate | [Convert it](#convert-a-record-of-a-04-release-candidate) with a script |
| 0.3.0 or earlier | It cannot be converted. [Create a new record](#create-a-new-record-after-030-or-earlier) |

## Before you begin

Press Ctrl-C in each terminal that runs `varve ui` or `varve serve`, and let other commands finish.
A server of the earlier release that is still running would keep writing to the old record.

Then [back up the record](backup.md) with the earlier release.

## Convert a record of a 0.4 release candidate

The conversion is a Python script. It needs `curl`, `tar`, and Python 3.9 or later with SQLite 3.37 or later, and no other package.
Check the two versions:

```sh
python3 -c 'import sqlite3, sys; print(sys.version.split()[0], sqlite3.sqlite_version)'
```

If either is older, use a newer Python for this alone. With [uv](https://docs.astral.sh/uv/), put `uv run --no-project --python 3.12 python` in place of `python3` below.

[Install the new release](install.md), then download its source, which holds the script and the schema it needs:

```sh
tag=$(varve version -o json | python3 -c 'import json, sys; print(json.load(sys.stdin)["version"])')
mkdir "$HOME/varve-source"
curl -fsSL "https://github.com/varveio/varve/archive/refs/tags/$tag.tar.gz" |
  tar -xz -C "$HOME/varve-source" --strip-components=1
```

This block writes the new database, then puts it in place of the old one, which stays in the home as `db.old`.
Storages, registered paths, descriptions, tags, attributes and inventories are carried over, and so is which inventory is in use. The listings stay where they are.
Times are cut to the microsecond. A Bucket's stored patterns and statistics are carried over only for its inventory in use.
Allow space for a second copy of `db/varve.db`. The script refuses a record that a process still has open. If it stops with an error, the home is as it was.

```sh
(
set -eu
umask 077
home=${VARVE_HOME:-$HOME/.varveio}
python3 "$HOME/varve-source/scripts/migrate-v04-to-v05.py" "$home/db/varve.db" "$home/db.new/varve.db"
mv "$home/db" "$home/db.old"
mv "$home/db.new" "$home/db"
)
```

The script names each tag, description, attribute, and AWS profile that the new release refuses, such as one that is too long or blank, or holds a control character.
Correct those with the release candidate, then run the block again.

The script converts the database alone. To put the new one in another home, also copy `inventories/` and `serve-token` there.

On Windows, use PowerShell for the download and the conversion:

```powershell
$tag = (varve version -o json | ConvertFrom-Json).version
$source = Join-Path $HOME 'varve-source'
New-Item -ItemType Directory $source | Out-Null
curl.exe -fL "https://github.com/varveio/varve/archive/refs/tags/$tag.tar.gz" -o "$source.tar.gz"
if ($LASTEXITCODE -ne 0) { throw "Download failed" }
tar.exe -xzf "$source.tar.gz" -C $source --strip-components=1
$record = if ($env:VARVE_HOME) { $env:VARVE_HOME } else { Join-Path $HOME '.varveio' }
python "$source\scripts\migrate-v04-to-v05.py" "$record\db\varve.db" "$record\db.new\varve.db"
if ($LASTEXITCODE -ne 0) { throw "Conversion failed" }
Rename-Item "$record\db" db.old
Rename-Item "$record\db.new" db
```

Delete `db.old` and `$HOME/varve-source` once the [check](#check-it-worked) passes.

## Create a new record after 0.3.0 or earlier

You add your storage again. You can carry over the descriptions, tags and attributes of the storage itself and of its registered paths.
Measurements and saved listings are not carried over, so you list each storage again.

With the earlier release, print your storage, and save the paths of each. This needs `jq`. Use your slug in place of `work`.
The last command counts the paths that a tag applies to, to compare later. Use a tag you set on the storage in place of `site=lab`.

If the record's home is on this disk, Varve registered its own folders there, and the new release refuses their tags.
Both commands leave out `.varveio` folders. If your home has another name, put it in place of `.varveio`:

```sh
varve storage list
varve find work: --all -o json |
  jq '{items: [.items[] | select(.path | split("/") | index(".varveio") == null)
    | {path, description, tags, attributes} | del(.[] | nulls)]}' > work.json
varve find work: --tag site=lab --all -o json |
  jq '[.items[].path | select(split("/") | index(".varveio") == null)] | length'
```

[Install the new release](install.md), and move the old home aside:

```sh
mv "${VARVE_HOME:-$HOME/.varveio}" "$HOME/varve-old-record"
```

A disk that you marked with `--write-marker` or `varve storage write-marker` has the file `.varveio-fs` at the top of its mount.
The ID in it is not in the new record, so `varve storage add` refuses the disk. Move the file aside, and add `--write-marker` to the `varve storage add` command below:

```sh
mv /mnt/work/.varveio-fs "$HOME/varve-old-record/work.varveio-fs"
```

To go back to the old record later, put this file back in place of the new one.

Add each storage under the same slug, with the options it had, then register its paths.
A file for `varve register` holds at most 1,000 paths and 1 MiB, so the loop sends 200 paths at a time. The count must be the same as before:

```sh
varve storage add /mnt/work --slug work
jq -c '.items | range(0; length; 200) as $n | {items: .[$n:$n + 200]}' work.json |
  while IFS= read -r batch; do
    printf '%s\n' "$batch" | varve register work: -f - --atomic || break
  done
varve find work: --tag site=lab --all -o json |
  jq '[.items[].path | select(split("/") | index(".varveio") == null)] | length'
varve inventory create work
```

The last command saves every name and size on the disk, which can take several minutes. For a Bucket, its owner pays for the LIST requests.

## Check it worked

Compare the counts with what you had, and look for your listings:

```sh
varve status
varve inventory list --all
```

To go back, stop Varve and [restore the backup](restore.md) with the earlier release.

## Next

- [Open the browser](open-the-browser.md)
- [Serve a record](serve-a-record.md)
