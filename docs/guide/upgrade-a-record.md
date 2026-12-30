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
Everything in the record is carried over, and the listings stay where they are.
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

You add your storage again. You can carry over the registered paths with their descriptions, tags and attributes.
Measurements and saved listings are not carried over, so you list each storage again.

With the earlier release, print your storage, and save the paths of each. This needs `jq`. Use your slug in place of `work`:

```sh
varve storage list
varve find work: --all -o json |
  jq '{items: [.items[] | select(.path != "") | {path, description, tags, attributes} | del(.[] | nulls)]}' > work.json
```

[Install the new release](install.md), and move the old home aside:

```sh
mv "${VARVE_HOME:-$HOME/.varveio}" "$HOME/varve-old-record"
```

Add each storage under the same slug, with the options it had, then register its paths:

```sh
varve storage add /mnt/work --slug work
varve register work: -f work.json --atomic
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
