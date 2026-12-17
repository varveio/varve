# Register a path

Give a folder, file, object or key prefix a description you can find again.

## Before you begin

Start with a path on storage you have already added. Use your own description
and substitute your path in the step for your storage. Include words you
are likely to remember, such as the purpose of a run.

To follow both examples, use an empty working folder on a disk you can add
as `work`. The setup adds the disk to your record and records `archive`
without contacting S3.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
```

## 1. Describe a path on your disk

Run `varve register` from the folder that contains `lab`. Use
`./lab/runs/42/out.dat` to describe the file alone, or the folder as shown.

Varve saves the description for everyone who uses the record and replaces
any previous description without asking. For the first measurement, see
[Registered paths](../concepts/registered-paths.md).

<!-- example: continue -->
```console
$ varve register ./lab/runs/42 --description 'Baseline run'
Registered work:…/lab/runs/42 (1 file, … on disk)
…
```

## 2. Describe a path in a bucket

Use `archive:atlas/2026/`, with the final slash, for the prefix. Without
the slash, Varve registers the prefix when nothing is at the key and the
prefix is registered or in the inventory in use, and the receipt shows the slash. See [Targets](../concepts/targets.md).

`--no-refresh` skips the first measurement, so this command sends no requests
to the Bucket. If the record already has a description, Varve replaces it
without asking.

<!-- example: continue -->
```console
$ varve register archive:atlas/2026/ --description 'Results kept for the paper' --no-refresh
Registered archive:atlas/2026/
…
```

On a public Bucket, `--anonymous` on `register`, `edit` or `tag` keeps the usual first measurement and sends no provider credentials. In a registration file, only items with `"refresh": true` can trigger a live read.

See the [register reference](../reference/cli/register.md).

## Check it worked

Run `varve show` on the path you registered. For the disk example, Varve
returns the description and saved figures without taking another measurement.

<!-- example: continue -->
```console
$ varve show ./lab/runs/42
Path:           work:…/lab/runs/42
Description:    Baseline run
Registered:     2026-12-03 17:51 UTC
Path measured:  2026-12-03 17:51 UTC, live
Kind:           directory
Coverage:       full
Files:          1
…
Size:           4.0 KiB
…
```

The description should match what you typed. `Registered` dates the record
entry. `Path measured` dates the figures below it and says where they came
from.

Use the same command with the address from step 2 to check the description
in the Bucket example. For the other fields, see the
[show reference](../reference/cli/show.md).

## Next

- [Tag a path](tag-a-path.md)
- [Registered paths](../concepts/registered-paths.md)
