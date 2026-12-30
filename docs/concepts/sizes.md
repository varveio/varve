# Size and space on disk

Size is the length of a file or object in bytes. Space on disk is what
the Filesystem allocated to hold a file. The two figures let you answer
different questions, such as how many bytes a copy would transfer and
how much room the files take on this disk.

## How it works

A Filesystem allocates space in blocks. A small file can take a whole
block, and a sparse file can have a long stretch of zeros that takes no
space on disk. Folder totals can include the blocks the Filesystem uses
for the folders themselves.

In a disk table, `ON DISK` shows space on disk. Wide output (`-o wide`)
also gives file lengths under `SIZE`. A Bucket's `SIZE` gives object lengths.
A remote Filesystem, such as HDFS, and an import-only one have `SIZE` alone:
their listings record no space on disk.
A mixed table uses `SIZE` for both figures, and a grouped `find` table
uses `SIZE` for lengths. The [output formats reference](../reference/output-formats.md)
defines the byte fields for scripts.

### Lower bounds and unknown figures

A whole-disk inventory saves one count of unread entries for the disk.
It cannot tell you which folders contain them. If the count is positive,
every figure drawn from that inventory has `truncated` coverage, even for a folder you can read in full.

When unread entries are the only known omission, most commands print the
measured figures without a mark and give the count in one note.
`find --group-by` still prefixes a group's measured count and size with
`≥` if any contributing path has truncated coverage.

A lower bound can equal the exact total. A dash (`—`) means the figure
is unknown. To measure one folder as it is now, run `varve du TARGET --live -o wide`.
See [Coverage](coverage.md).

### Hard links

Two hard links can give one file two names on a disk. Varve counts the
file once in a `du` total that covers both names. The child rows can each
include it, so adding those rows can count more files than the parent
shows.

A copy that uploads each name to a Bucket creates one object per name.
The Bucket can therefore hold more objects than the disk held files even
when the copy preserves every byte.

## Example

This example makes a seven-byte `out.dat` and adds its disk to the record.
The file goes in an empty example folder, and Varve also registers `lab`.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 7 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
```

The wide listing reads one level of the disk and saves nothing.

<!-- example: continue -->
```console
$ varve ls ./lab/runs/42 --live -o wide
Listed live at … UTC · one level
NAME     KIND  FILES  ON DISK  MODIFIED  REGISTERED  SIZE  ISSUE
out.dat  file      1  4.0 KiB  0s ago                 7 B  —
```

`SIZE` gives the seven bytes in `out.dat`. On this disk it takes
4.0 KiB. A disk that allocates space differently can give another figure.

## What it does not do

A folder's total cannot tell you how much space deleting it would free.
Another folder may still hold a hard link to the same file.

## Related

- [See sizes by folder](../guide/see-sizes.md)
- [Refresh](refresh.md)
