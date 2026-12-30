# varve search: rules

Search displays registered paths and the fields that matched the search terms.

## The MATCH column

Use the path columns of [find](find.md). In wide output, append MATCH (`match`) as the last column. Join `match.fields` with `,`.

## Count attribute values

`search` takes `--facet @KEY` and `--facet-limit N` as [find](find.md#count-the-values-of-an-attribute) does.
It counts the paths that the words and the filters match, prints the facet columns of find, and has no MATCH column.
