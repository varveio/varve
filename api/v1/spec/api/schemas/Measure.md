# Measure: rules

**A sum of what is known.** Each size adds up the values that
the listing records for the set and counts beside it what it
leaves out, as a cost counts its `unpriced_objects`:
`unsized_files` the files whose length is not recorded, and
`unmeasured_entries` the entries whose space on disk is not,
a file with several names once, as the sizes count it. A value
that is not known never makes a size null: a folder of an empty
file and of a file whose length is not recorded has a
`size_bytes` of 0 and an `unsized_files` of 1. Where the set has
something to size and the listing records the value for none of
it, the size is null and the count beside it has every one. Both
counts are 0 when the sizes are whole. A size beside a count
above 0 is the size of a part and a lower bound of the whole. A
client shows it as it is, with no mark for that, and says once,
for the measurement that holds the others, how many it leaves
out. The counts are apart from the coverage (`Coverage`), which
says whether the listing reached the entries: an entry it left
out is in no count, and the marks of a `truncated` coverage
stay. Above the prefix of an imported listing of one prefix the
counts are of the files of that listing, as every figure there
is (`file_count`).
