# Browse a folder

Use `varve ls` to see the contents one level below a folder or key prefix.

## Before you begin

On your own disk with live listing on, plain `ls` reads the folder when no inventory is in use.
With an inventory in use, plain `ls` reads the saved listing and can show folder totals.

For a Bucket with no inventory in use, plain `ls` lists the prefix live when live listing is on.
For a public Bucket, `varve ls s3://1000genomes/phase3/ --anonymous` works before or after you add it. The Bucket owner pays for live LIST requests.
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

In the browser, the **Inside** tab lists the same level. A bookmark marks a registered
row and opens its **Details**, and the **Description** column holds its description.

## Next

- [Register a path](register-a-path.md)
- [See sizes by folder](see-sizes.md)
