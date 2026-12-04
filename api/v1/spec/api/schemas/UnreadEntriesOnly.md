# UnreadEntriesOnly: rules

The member is present only
then. It is absent in every other case: a read that stopped
early, at a time limit, at an entry budget or otherwise; one that
could not establish a folder's device; an external
inventory whose maker filtered what it lists; a reason that is not
known; a read that had unread entries and another reason too; and
`full` coverage. A client never infers it from
`exclusions.permission_denied`, `exclusions.io_error`,
`exclusions.over_budget` or `unread_entries`: a read that also
stopped early may have any of them.

It changes no figure and bounds none. The counts and known sizes
are what the read measured, and nothing says what the unread
entries hold: one of them may be a folder that holds most of the
storage. A client may show the measured figures without a lower
bound mark and say once how many entries could not be read; where
the member is absent, it keeps the mark.

Where the answer is read from an inventory, the count is the
inventory's, of everything it lists and not of one path or page
alone: every page of the inventory and every path read from it
gives the same count, which is never added up over them. A result
made from several reads, such as a group of paths, pages joined
into one body, or a machine's usage of several Filesystems,
keeps its bounds unless the result itself carries this member.
The member is the proof and nothing else is: not the last of the
reads, not a count beside the result, and not what each read
said of itself. A result gives it only when every shortfall that
contributes to it is of this kind, and then counts each
inventory's unread entries once.
