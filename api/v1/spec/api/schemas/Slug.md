# Slug: rules

Every
machine, Bucket and cloud account has one. A Filesystem has one
only when it is given one (`addStorage`, `updateStorage`): one
without is named by its machine's slug, a colon and the absolute
path of its mount point on that machine (`laptop:/mnt/work`), the
TARGET the command line places as *Placing a machine's path* in
`FilesystemSettings` says, and through this contract by its ID.
Machines,
Filesystems and Buckets share theirs, because `slug:` in front of a
path has to name one of them; cloud accounts have slugs of their
own. A slug can be changed, and then stops naming the resource at
once; an ID never changes. Two kinds of slug are refused with
`INVALID_REQUEST`: one with the shape of an ID, which is any type
code, an underscore and twenty characters
(`^[a-z][a-z0-9_]*_[0-9a-v]{20}$`), so that an ID of a kind a
later release adds is no slug today; and a reserved one. The
reserved slugs are the words that in front of `://` are a scheme,
and a single letter, which in front of a colon is a Windows
drive. The schemes are `file`, the `Protocol.scheme` of every
protocol the server has, such as `s3` and `vercel`, every alias scheme in
`Protocol.aliases` (`b2`, `r2`, `t3` and `tigris`), and those it must never
read as a slug with a key after it:
`varve`, `http`, `https`, `ftp`, `sftp`, `ssh`, `nfs`, `smb`,
`hdfs`, `abfs` and `abfss`. No other word is reserved: `data`,
`local` and `remote` are slugs like any other. A new minor
version may reserve more schemes, and no patch release does
(*Stability* in spec/api/README.md). It refuses the new word only when a
slug is given:
a resource keeps the slug it has, and is still found by it and by its
ID. The CLI also still takes it in `SLUG:PATH`, unless it is the scheme
of a protocol that the version adds, such as `vercel`
([head lookup](../../cli/targets-forms.md#look-up-the-head)).

A resource added without a slug may take one from its name, by the same
rules. When it cannot, `SLUG_REQUIRED` gives the reason: `invalid` for a
name outside the form or with the shape of an ID, `reserved` for a
reserved word, and `in_use` for a slug another has.

## Related rules

- [Placing a machine's path](FilesystemSettings.md)
- [Stability](../README.md#stability)
