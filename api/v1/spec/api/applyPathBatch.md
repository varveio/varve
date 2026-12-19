# applyPathBatch: rules

What a later file means for a path it leaves out is not decided, and a
file says nothing of its own form.

Each item is one `registerPath` request: it
registers its path when the path is not registered, and sets and
removes what it gives as a patch would. So an item with nothing but
`path` registers that path (`created`, or `unchanged` when it is
registered already), and an item that only removes still registers
a path that is not registered (`created`), having nothing to remove
there. A batch only adds and edits: a path it does not name is left
alone, and nothing is unregistered. A new path gets its first
observation from the inventory in use; a live observation is
taken only for an item that says `refresh: true`
(`PathBatchItem.refresh`), and for no other.
The look at the path that registering makes (`registerPath`) is not
skipped.

**What a result shows.** The `result` of an item that was written
is the path as the record has it after the whole batch, with
`atomic` and without it, and not as it was when that item was
written. So its `effective_tags` hold what a later item of the
same request wrote on a path above it: when a batch registers
`atlas/runs/43` and then sets `stage` on `atlas`, the first
item's result has `stage`, inherited from `atlas`, as `getPath`
would then answer it. `created` and `changed` say what the item
itself did.

**Stored totals.** In a Bucket whose stored totals are complete, each
new path gets the stored totals that registering the items one at a
time, in their order, gives (`analyzeInventory`, *When stored totals
are cleared*). Where the new path of an earlier item is above or under
it, or under the registered path it takes its objects from, they are
stored in a write of their own once the batch is written, and until
then it has none.
