# varve paths: rules

- Without --nearest, `paths TARGET` and `find TARGET` send the same request and print the same rows, in every format: those rows are described once, in the entry of find. With --nearest the rows are those of `listPaths`, in the columns `registered`

- When nothing is registered at or under the folder, or with --nearest under it,
  exit 0. With `table` and `wide`, nothing on standard output, and the note
  `no registered paths at or under slug:path`, with --nearest
  `no registered paths under slug:path`, with its steps, in this order: the step
  to see what is in `slug:path`, when present ([*The step to see what is in a
  folder*](../output-terminal.md#the-step-to-see-what-is-in-a-folder)), and `to register it: varve register slug:path`. The
  note and its steps are on standard error, and standard output stays empty.
  `tsv` prints the header row `paths --all -o tsv` prints, with no row under it,
  and nothing with `--no-header`; JSON prints the answer whole; with either the
  note is not printed

- With `table` and `wide` there is no source line ([*Text for
  people*](../output-terminal.md#source-lines)): the rows are registered paths, each with its own age
  in REFRESHED

## Validate the sort word

- `--sort` takes the words of its `one_of`, with --nearest and without, and
  sends the word as typed in `sort`. A word outside them is a mistake of the
  command line ([*The command line's own mistakes*](../errors.md)):
  `--sort needs WORDS, got "WORD"`, WORDS those of the `one_of`. Without
  --nearest, `--sort` and `--reverse` order the rows as they do for `find`, and
  `kind` and `tags` are a mistake of the command line,
  `--sort WORD needs --nearest`, WORD the value given to --sort

- With --nearest, `--sort` and `--reverse` order the registered paths of the
  walk. `listPaths` is sent `sort`, and with `--reverse` `direction: desc`, and
  it settles the order over every row before `limit` and the cursor
  (`PathSortParam`): a page, and with --all the pages joined, are a run of that
  one order, and the command sorts nothing itself.
  `varve paths work: --nearest --sort registered --reverse` sends
  `nearest_descendants=true&sort=registered&direction=desc`. `--reverse`
  without `--sort` is path order the other way round. A registered path has no
  issue, so `issue` is no word of this `--sort`: `--sort issue` is a mistake of
  the command line as any other word outside the flag's `one_of` is ([*The
  command line's own mistakes*](../errors.md))

- In both modes, the `--sort` words shared with `find` follow the ordering
  rules of `PathSort`. With `--sort tags`, rows with the same tags are in path
  order.

## The sort flag

Send the sort word as typed, in either form of the command: `sort` of
`queryPaths` without --nearest and of `listPaths` with it. `on_disk` is
the space on disk alone, so a Bucket's rows, which have none, come last.
Without --nearest, queryPaths' `PathSort` has neither kind nor tags. The [sort validation rule](#validate-the-sort-word) gives the error for either word.

## The TARGET argument

Without --nearest send the [find TARGET request](find.md#the-target-argument). With --nearest send the storage, `under_path` and `nearest_descendants=true`.

## The nearest flag

Use `listPaths` with `nearest_descendants=true` instead of `queryPaths` (see `operation_when`).
An automatic registration is passed over, as if its folder were not registered, and the first manual registration on each branch below it is listed.
With `--include-automatic`, send `include_automatic=true`: an automatic registration is then the first registered path on its branch.

## The nearest SIZE column

Apply the [single-figure headings](../output-human.md#read-a-byte-figure) to the registered path's observation.

| Storage | Figure |
|---|---|
| Filesystem, headed ON DISK | Use observation.entry.allocated_bytes for a file and observation.subtree.allocated_bytes otherwise. |
| Bucket, headed SIZE | Use observation.entry.size_bytes for an object and observation.subtree.size_bytes otherwise. |

In TSV, `size_bytes` gives the size.

## The nearest ON DISK column

Use the same entry or subtree as [SIZE](#the-nearest-size-column).
In wide output follow the [two-figure headings](../output-human.md#read-both-byte-figures): SIZE with file length for a Filesystem and ON DISK with space on disk for a Bucket.
In TSV, `allocated_bytes` gives space on disk.

## The nearest MODIFIED column

Select observation.entry.last_modified_at or observation.subtree.last_modified_at by the same kind rule as [SIZE](#the-nearest-size-column).

## The nearest ATTRIBUTES column

Apply the [TSV object encoding](../output-columns.md#encode-a-tsv-value) to the path's own attributes.
With none, print the empty object `{}`. The member is never null, so the cell is never `\N`.

## The nearest UNSIZED column

Use observation.subtree.unsized_files. Without a `subtree`, use the [TSV null `\N`](../output-columns.md#encode-a-tsv-value).

## The nearest UNMEASURED column

Use observation.subtree.unmeasured_entries. Without a `subtree`, use the [TSV null `\N`](../output-columns.md#encode-a-tsv-value).

## The nearest KIND column

Read observation.kind. For a path never refreshed, print `—`.

## The nearest PATH column

Display the path as a TARGET, `slug:path`. In TSV use two columns, the storage ID and the path.

## The nearest REFRESHED column

Show observation.observed_at as an age, or `never` for a path that has not been measured.
