# The path map

`VARVE_PATH_MAP` says that a folder of this machine is a place the record
knows under another address, for a checkout seen inside a container or a
disk mounted elsewhere. It is read by the client, sent nowhere and
written nowhere. It is experimental ([*Stability*](stability.md)): its `,` and
`=`
cannot be part of a path it names, so the form of its value may change.

    VARVE_PATH_MAP=/workspaces/proj=mac:/Users/me/proj

The value is entries separated by `,`; an entry is `LOCAL=TARGET`, split
at its first `=`. `LOCAL` is an absolute path on this machine; `TARGET`
is a `HEAD:REST` target. A path on this machine (forms 2 and 3 of
[the target forms](targets-forms.md#choose-the-target-form)),
once absolute, that is `LOCAL` or under it by whole components is
replaced by `TARGET` with the rest of the path joined on by `/`, and by
nothing when `TARGET` ends in `:` or `/`: `/workspaces/proj/runs/42`
becomes `mac:/Users/me/proj/runs/42`. When several entries fit, the
`LOCAL` of the most components wins, wherever it stands. The result
is read as if it had been typed. A path no entry fits is a path of the
record's own machine, as without the map; through a server it is
placed by its disk's marker or refused, and never by its spelling
([server placement](targets-scope.md#place-an-unmapped-local-path-through-a-server)). The map applies to every
TARGET and to nothing else: not to PATH, LOCATION or a `file://` URI,
and output is never mapped back. An entry without `=`, a `LOCAL` that is
not absolute or is given twice, or a `TARGET` that is not `HEAD:REST` is
a mistake of the command line, reported by any command that reads a path
on this machine.
