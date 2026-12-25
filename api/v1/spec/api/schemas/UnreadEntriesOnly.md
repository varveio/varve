# UnreadEntriesOnly: rules

The member is present only
then. It is absent in every other case: a read that stopped
early, at a time limit, at an entry budget or otherwise; one that
could not establish a folder's device; an
inventory a client committed whose maker filtered what it lists; a reason that is not
known; a read that had unread entries and another reason too;
an inventory whose count of unread entries is not exact, such as
one whose listing counted unread entries by their count alone before a refresh recorded
places, nested mounts included, whose read may have met the same
entries, or one that records places too many to record by their
count alone; and `full` coverage. A client never infers it from
`exclusions.permission_denied`, `exclusions.io_error`,
`exclusions.over_budget` or `unread_entries`: a read that also
stopped early may have any of them.

It changes no figure and bounds none. The counts and known sizes
are what the read measured, and nothing says what the unread
entries hold: one of them may be a folder that holds most of the
storage. A client may show the measured figures without a lower
bound mark and say once how many entries could not be read; where
the member is absent, it keeps the mark.

Where the answer is read from an inventory that records where
its unread entries lie (`InventoryResult`), the count is of those
at or under the path or page, or of those it lies under. Where
the answer is read from any other inventory, the count is the
inventory's, of everything it lists and not of one path or page
alone: every page of the inventory and every path read from it
gives the same count. A count is never added up over paths or
pages. A result
made from several reads, such as a group of paths, pages joined
into one body, or a machine's usage of several Filesystems,
keeps its bounds unless the result itself carries this member.
The member is the proof and nothing else is: not the last of the
reads, not a count beside the result, and not what each read
said of itself. A result gives it only when every shortfall that
contributes to it is of this kind, and then counts each
inventory's unread entries once.
