# Find file-name patterns

Use `varve patterns` to see what fills an S3 prefix or local folder.
Varve discovers recurring file-name and path patterns, reporting file counts, total sizes, and outlier files with no regex needed.

## Before you begin

On your own storage, add the Bucket or disk first with [Add a bucket](add-a-bucket.md) or [Add a disk](add-a-disk.md).
With a saved listing in use, `patterns` reads offline.
Without one, it lists your folder or supported Bucket live, and the Bucket owner pays for cloud LIST requests; see [Buckets you can read live](see-sizes.md#buckets-you-can-read-live).

`varve patterns` works on directories of photos, partitioned Parquet data, training checkpoints, logs, and other repetitive naming conventions.
It reads file metadata without opening file contents.
For a public Bucket, you can run it once with `--anonymous` and save nothing to your record.

## 1. Find patterns in an S3 prefix without setup

This command lists `1000G_2504_high_coverage/` in the public [1000 Genomes](https://registry.opendata.aws/1000-genomes/) S3 bucket without credentials and saves nothing.
It reads object names and sizes live over the network; the Bucket owner pays for the LIST requests.

<!-- example: seed=empty bucket=1000genomes -->
```console
$ varve patterns s3://1000genomes/1000G_2504_high_coverage/ --anonymous
Listed live at …
s3://1000genomes/1000G_2504_high_coverage/  6,659 files · 49.3 TiB
  9 patterns hold 6,624 files (99%) · 49.2 TiB (>99%) · from 6,659 sampled names
      FILES        SIZE  PATTERN (largest first)
      5,008    37.6 TiB  per suffix: data/ERR{3239276..3243163 · >256 values}/{HG,NA}{00096..21144 · >256 values}.final{.cram,.cram.crai}
                .cram 2,504 files · 37.6 TiB | .cram.crai 2,504 files · 3.2 GiB
                         e.g. data/ERR3239276/NA06985.final.cram
      1,396    10.1 TiB  per suffix: additional_698_related/data/ERR{3988761..3989458}/{HG,NA}{00405..20358 · >256 values}.final{.cram,.cram.crai}
                .cram 698 files · 10.1 TiB | .cram.crai 698 files · 916.5 MiB
         44     1.5 TiB  per suffix: working/20201028_3202_raw_GT_with_annot/20201028_CCDG_14151_B01_GRM_WGS_2020-08-05_chr{1..22}.recalibrated_variants.vcf{.gz,.gz.tbi}
                .gz 22 files · 1.5 TiB | .gz.tbi 22 files · 2.9 MiB
  + 6 smaller patterns · 176 files · 76.1 GiB · --full shows them
  Outside all 9 patterns: 35 files · 80.3 GiB
  Key: per suffix = files that differ only in their ending, counted together
stderr> …
```

Nine patterns cover 6,624 of the 6,659 files in this prefix and pair companion suffixes such as `.cram` with `.cram.crai`.
The remaining 35 files appear on the `Outside` line.
A range of numbers or dates with no count, such as `{1..22}`, has every value; `· >256 values` or `· 28 values` after it says how many of them it has.
`--values` names the first five that are missing from a sequence, and a line under a pattern says when it lacks some combinations of its values.
When the patterns cover too little, Varve shows at most three of the largest, then immediate folders and largest files, and a `Next:` line with the command for a folder worth reading alone.

## 2. Query offline and get machine output

Saving an inventory is optional, but it lets repeat queries run offline without listing the bucket again.
This step lists all 477,714 objects in `1000genomes` (5.1 s in the [measured run](../../README.md#try-it-on-a-public-bucket)), saves their names and sizes in your record, and bills the owner for LIST requests.

<!-- example: continue bucket=1000genomes -->
```sh
varve storage add s3://1000genomes --s3-region us-east-1 --anonymous
varve inventory create 1000genomes
```

Use `--full` to print every returned pattern at full width, `--values` for the values and ranges of each varying part, or `-o tsv` and `-o json` for scripts and agents.
Both flags change the table only, and are refused with `-o tsv` or `-o json`.
In TSV output, paired suffixes appear as separate rows. `pattern` has numbered placeholders (`{1}`, `{2}`, `{3}`), and `display_pattern` the values or ranges the table shows. Both write a brace or a backslash of a name itself as `\{`, `\}` or `\\`.
Every row repeats `abstained`, which is `true` when the patterns cover too little to describe the folder, and `coverage`, which is `truncated` when the figures are lower bounds.

<!-- example: continue -->
```console
$ varve patterns 1000genomes:1000G_2504_high_coverage/ -o tsv
pattern	display_pattern	file_count	size_bytes	example	unsized_files	allocated_bytes	abstained	coverage
data/ERR{1}/{2}{3}.final.cram	data/ERR{3239276..3243163 · >256 values}/{HG,NA}{00096..21144 · >256 values}.final.cram	2504	…	data/ERR3239276/NA06985.final.cram	0	\N	false	full
…
```

For Bucket prefixes over 1,000,000 objects without stored patterns, Varve refuses the read unless you pass `--read-large` (bounded to 30 seconds) or analyze the inventory first.
See [Use output in scripts](use-output-in-scripts.md) and the [`patterns` command reference](../reference/cli/patterns.md).

## 3. Find patterns in a local folder

Add the disk that holds your folder, then run `varve patterns` on the folder path.
With no saved inventory, Varve walks the folder live, counts each hard-linked file once, and reports space on disk; pass `--max-duration 30s` to bound a large walk.

Start in an empty folder so you do not overwrite existing files. This example creates six 4 KiB files in `./photos`, adds its disk, and finds their pattern:

<!-- example: seed=empty -->
```sh
mkdir -p photos/2026/01
for i in 1 2 3 4 5 6; do head -c 4096 /dev/zero > "photos/2026/01/IMG_000${i}.jpg"; done
varve storage add ./photos
```

<!-- example: continue -->
```console
$ varve patterns ./photos --full
Listed live at …
…/photos  6 files · 24.0 KiB on disk
  1 pattern holds 6 files (100%) · 24.0 KiB (100%) · from 6 sampled names
  Ranges show the smallest and largest values seen. A name with letters in place of a numeric range, such as chrX among chr1 to chr22, is in another row or outside the rows.
      FILES     ON DISK  PATTERN
          6    24.0 KiB  2026/01/IMG_{0001..0006}.jpg
                         e.g. 2026/01/IMG_0001.jpg
  Outside the pattern: 0 files · 0 B
```

On-disk space can vary slightly by filesystem block size.

## Check it worked

Add the covered file count and the `Outside` file count: together they match the target's total.
Rounded table sizes may differ slightly; use `-o json` for exact byte totals, and check for lower-bound marks on incomplete listings.

Discovery samples up to 65,536 names (reserving up to 32 slots for the largest files above that cap).
Varve then recounts every file in the folder and keeps up to 15 pattern groups per request, including with `--full`.
Patterns describe observed names and are not selection globs; see [How Varve finds file patterns](../internals/file-patterns.md).
To run the same pattern-inference engine standalone or embed it as a Go library without Varve's record, see [Pathshape](https://github.com/varveio/pathshape).

## Next

- [See sizes by folder](see-sizes.md)
- [Break down a bucket's cost](break-down-a-cost.md)
- [Use output in scripts](use-output-in-scripts.md)
- [Command reference: `patterns`](../reference/cli/patterns.md)
