# Mark a disk

Give Varve a way to recognize a disk when you mount it again.

## Before you begin

Use a disk you have added as `work`. Check the mount on the `Path` line
of `varve storage show work`. On exFAT or vfat, mount the disk for
yourself with group and world write access turned off.

To try this on a disposable disk, open a [practice record](../concepts/record.md#example)
in an empty folder on that disk and add it.

<!-- example: seed=empty -->
```sh
varve storage add . --slug work
```

## 1. Write the marker

Varve writes the disk's ID to `.varveio-fs` at the top of the mount.
It preserves any existing file. From now on Varve refuses to read the
mount if the marker is missing.

<!-- example: continue -->
```console
$ varve storage write-marker work
Wrote marker …/.varveio-fs
```

## Check it worked

Confirm the setting and check the mounted disk.

<!-- example: continue -->
```console
$ varve storage show work
…
Marker:               required
…
$ varve machine check
Every Filesystem that requires its marker is in place.
```

If the disk later moves, use its new mount point in
`varve storage edit work --path /mnt/work2`. Varve verifies the marker
there before saving the new mount.

## Replace the disk

When a new disk takes the place of the old one for good, Varve refuses it:
it has no marker, and Varve never writes one onto another volume than the
one it recorded. Mount it at the same path, then:

1. Run `varve storage show work` and copy the ID on its `ID:` line.
2. Write that ID, alone on one line, into the file `.varveio-fs` at the top of the new disk.
3. Run `varve storage add` with the path of the mount.

## Next

For a first look at the disk, [browse a folder](browse-a-folder.md).

To retire the disposable example, keep the same disk mounted. Remove
the example registration and storage, then move the marker named in the
receipt into your practice folder. These commands use `jq` and stop if
the disk has other registrations or inventories.

<!-- example: continue -->
```sh
varve unregister .
marker=$(varve storage remove work -o json | jq -er '.marker_path') && mv -i -- "$marker" ./retired-marker
```
