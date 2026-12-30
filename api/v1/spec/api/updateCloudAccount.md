# updateCloudAccount: rules

`aws` on a cloud account of another provider is refused with
`INVALID_REQUEST`.

A cloud account whose provider, or one of whose stored settings, this
server does not know, as a later release may have recorded, takes no
patch here: a patch of it, a new slug alone included, is refused with
`INVALID_REQUEST` and no `field`, before anything is written. Such a
cloud account is removed as any other is (`removeCloudAccount`).

[Descriptions and tags](tags-and-descriptions.md) gives the rules of
`description` and `tags`.
