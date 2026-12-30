# UsageQueryParam: rules

`query` says which files a usage report counts. It takes the syntax of
[`PathFilter.query`](PathFilter.md#query), read for one file of the
listing rather than for a registered path. This page repeats none of
the syntax; it says which fields a file has.

```
project:atlas ext:bam file_size:>=1GiB modified:<now-90d
```

## The fields of a file

| Field | For a file | Match | The same word in a paths query |
|---|---|---|---|
| `key`, `"key"` | the tag's effective value at the file: from the nearest registered path at or above it that has the key, paths above the request's `path` included | text | the effective value at the path, by the same rule |
| `file_size` | its length | size | the sum of its files' lengths |
| `on_disk` | its space on disk; an object of a Bucket has none | size | its space on disk |
| `size` | the figure it is shown by: `on_disk` in a machine's Filesystem, `file_size` in any other storage | size | the same |
| `modified` | its modification time | time | the newest modification under the path |
| `ext` | its extension, as `UsageParts.types` labels it | text | refused |

- A file with no value meets no condition on the field, as in a paths
  query. A file of unknown length has no `file_size`; a file whose
  space on disk is unknown has no `on_disk`.
- A file with no modification time has no `modified`, so
  `-modified:<now-90d` keeps undated files. A file dated after the
  listing's end has its time as `modified`: a machine's report, whose
  listing's end is its oldest Filesystem's, can hold such files.
- `now` is the time of the request, as in a paths query, not the end of
  the listing.
- `ext` is lower-case, at most eight ASCII letters and digits, and looks
  through a compression suffix: `x.fastq.gz` is `fastq`. It takes a
  list, as `ext:bam,cram`, and `*` patterns, as `ext:fast*`, but no
  comparison or range, as `path` in a paths query. A value is
  compared in lower case, so `ext:BAM` is `ext:bam`. A file with no
  extension has no `ext`, so `ext:""` matches no file and `-ext:*` keeps
  the files with no extension.
- `-KEY:*` keeps the files with no value of the tag.
  `(-KEY:* OR KEY:a)` keeps those with no value or `a`.

A size band of `UsageParts.size_bands` is a range of `file_size`, as
`UsageSizeBand` writes it.

## What a file does not have

The reserved words are the same in both kinds of query, so a text
names the same field wherever it is read. A field a file does not have
is `INVALID_REQUEST`, at the span of the term's head, or of the word
for free text:

| Written | Refused with |
|---|---|
| `path:` | `path: is not read for files; the request's path says where to look` |
| `files:` | `files: counts a path's files; each row here is one file` |
| `registered:`, `refreshed:`, `refresh:`, `automatic:`, `registration_method:` | `registered: is of a registered path, not of a file; it is read in a paths query`, naming the word |
| `direct:KEY:` | `direct: is of a registered path; for a file write KEY:…, the tag that applies to it` |
| `@key:` | `an attribute is set on a registered path; a file has none` |
| free text | `free text is not read for files; write a condition, as ext:bam` |

Every other refusal of a paths query holds here too: `cost`, `is` and
`has`, the response's names for the figures, and `file-size` and
`on-disk`. A response's name for a field a file has not is refused as
that field, naming both: `file_count is the response's name for files;
files: counts a path's files; each row here is one file`. A refusal
that would offer to search for text does not, since free text is
refused here, and one that would offer a term refused here gives that
term's refusal instead: `PATH:x` is refused as `path:x` is.

## Sending it

`query` is one value of 1 to 4,096 characters of UTF-8, percent-encoded
as any query parameter. Given twice, it is `INVALID_REQUEST`.

- Send `+` as `%2B`: an offset sent as a raw `+02:00` reads as a space,
  which ends the term before the offset, and the term is refused.
- A query of 4,096 characters can exceed what a proxy admits in a
  request line. The bound is the same as `filter.query`'s.

A query whose conditions cannot all hold, as
`modified:>=2026-03-02 modified:<2026-03-01`, matches no file and is no
error.

A query that cannot be read is `INVALID_REQUEST` with `details.field`
`query`, and `details.start` and `details.end` as for
[`filter.query`](PathFilter.md#query): for `ext:bam registered:>now-7d`,
the message is `query: registered: is of a registered path, not of a
file; it is read in a paths query (at character 9)` and the details are
`{"field": "query", "start": 8, "end": 19}`.

[The shared table of a usage report's queries](../usage-query.golden.json)
names how the server reads each of its queries, as
[the table of paths queries](../filter-query.golden.json) does.
