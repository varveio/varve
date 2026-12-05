# Browse a folder

Use `varve ls` to see the contents one level below a folder or key prefix.

## Before you begin

On your own disk with live listing on, plain `ls` reads the folder when no inventory is in use.
With an inventory in use, plain `ls` reads the saved listing and can show folder totals.

For a supported Bucket with no inventory in use, plain `ls` lists the prefix live when live listing is on.
Use this for a one-off look. The Bucket owner pays for live LIST requests.
For fast repeat or offline reads, put a saved listing covering your prefix in use. See [Change a storage's settings](change-storage-settings.md).

To try the disk example, start in an empty folder on a disk you can add.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
```

## 1. List the folder

Keep three columns in view with `--fields`. The live read lists one level and saves nothing.

<!-- example: continue -->
```console
$ varve ls ./lab/runs --fields display_name,kind,file_count
Listed live at … UTC · one level
For folder totals: varve du ./lab/runs
NAME  KIND       FILES
42    directory      —
43    directory      —
```

The dashes mean this read has no totals for the two folders. Add `--all` when you need every row.

## 2. Look inside run 42

List run 42 itself to see its file. If you have an inventory in use, add `--live` for current contents.

<!-- example: continue -->
```console
$ varve ls ./lab/runs/42 --fields display_name,kind,file_count
Listed live at … UTC · one level
NAME     KIND  FILES
out.dat  file      1
```

## Check it worked

`Listed live at` gives the time Varve read the folder. Here it found one file, `out.dat`.

## Find patterns in file names

Run `summary` on a folder of logs to see which names follow the same layout.
This example uses `~/.codex/sessions` on a disk named `home`. If you have
already added the disk, skip the first command.

<!-- example: seed=disk disk=~/.codex/sessions -->
```sh
varve storage add ~/.codex/sessions --slug home
```

<!-- example: continue disk=~/.codex/sessions -->
```console
$ varve summary ~/.codex/sessions
Listed live at … UTC
home:…/.codex/sessions  30 files · … on disk
  1 layout holds 30 files (100%) · … (100%) · from 30 sampled names
      FILES     ON DISK  LAYOUT
         30           …  2026/05/{A=01..30}/rollout-2026-05-{=A}T09-14-13-{id}.jsonl
  Outside the layout: 0 files · 0 B
  e.g. 2026/05/01/rollout-2026-05-01T09-14-13-019e4ef6-bbfa-7340-aad5-000000000001.jsonl
```

The layout covers all 30 session logs. The day in the folder name
(`{A=01..30}`) appears again in the file name (`{=A}`).

Templates describe the sampled names. They cannot be used as selection globs.
[How Varve chooses layouts](../internals/file-patterns.md).

## Next

- [Register a path](register-a-path.md)
- [See sizes by folder](see-sizes.md)
