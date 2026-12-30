# addCloudAccount: rules

**Which cloud account it is** is settled first, in this order:

1. By the provider's own ID. When the request gives
   `provider_account_id` and a cloud account of that `provider`
   is recorded with it, the request is about that one.
2. Otherwise by slug. When the request gives a `slug` that a
   cloud account has, the request is about that one.
3. Otherwise it is a new cloud account.

**A repeat is safe.** A request about a cloud account that is
already recorded adds none: it answers 200 with `created: false`
and changes nothing. What it gives is compared with what is
recorded and never applied, by the rule of `addStorage`: an
absent member is not compared, `tags` is compared key by key, and
every other member given (`provider`, `slug`, `name`,
`provider_account_id`, `description`, `aws.profile`) must equal
the recorded value. A difference is `CLOUD_ACCOUNT_CONFLICT`,
whose details name the cloud account found and the first member
that differs, in that order, with `tags` last and its keys in
ascending order of their bytes. `provider` comes first, so when
the provider's ID names one cloud account and the slug another,
the one found by the provider's ID is the one named, and the
field is `slug`; and a slug that a cloud account of another
provider has is a conflict in `provider`, whatever else differs.
This operation never answers `SLUG_IN_USE`.

**A new cloud account** takes the slug given. Without `slug` it
takes its `name`, unchanged, when that is a valid slug no cloud
account has; otherwise the request is refused with
`SLUG_REQUIRED`. [Descriptions and tags](tags-and-descriptions.md) gives
the rules of `description` and `tags`.
