# PathUsage: rules

The members here are the ones whose names are
settled: every count and size is a `Measure`, under one of the four
words `subtree`, `direct` and `own` (and `entry`, which a usage report
has for a path that is a file or an object, and for nothing else). For a Bucket
it says what keeping the objects stored costs a month, in
`estimated_storage_cost` beside the `subtree` of the path, of each
child and of each storage class, and `pricing` says by which
prices (*Estimated cost* in spec/api/wire-rules.md). For a path that is one
object, that
cost is the object's own (`kind`). The panels of the browser's
page are its parts, which only a request that asks for them
has (`UsageParts`). Where the inventory
records no length for a file, every `Measure` that counts the file
leaves it out of `size_bytes` and counts it in `unsized_files`
(`Measure`), and an order by size puts a null after every
figure. Where the inventory left something out, `coverage` is
`truncated` and every `Measure` here is a lower bound, and so is
every amount of a cost: no figure of such a usage report is shown
as exact. A client marks each as a
lower bound, or, where `unread_entries_only` is beside the
coverage, shows the measured figures and says once how many
entries could not be read (`UnreadEntriesOnly`).

## Related rules

- [Estimated cost](../wire-rules.md#estimated-cost)
