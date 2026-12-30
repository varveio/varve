# updatePath: rules

A member that is absent is unchanged; null removes; a value sets. Inside
`tags` and `attributes` the same holds for each key, so removing one tag
keeps its siblings, and two writers of different keys never overwrite
each other. A later write of the same key replaces the earlier value,
with no conflict.
[Descriptions and tags](tags-and-descriptions.md) gives the rules of
`description` and `tags`.
