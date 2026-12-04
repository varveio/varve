# PathGroupValue: rules

## truncated_count

The value's figures keep
their bounds while this is above 0. A value has no member
that says its paths are short of counted unread entries
alone, so nothing lifts the bounds of a value in this
release: only an `unread_entries_only` on the value itself
could, counting each inventory's unread entries once
(`UnreadEntriesOnly`), and a client infers none from the
value's paths, from the group's storages or from another
answer.
