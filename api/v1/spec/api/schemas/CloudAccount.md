# CloudAccount: rules

It is always called a cloud
account, never an account. It is a plain resource, not a storage:
it has no paths and holds no credential, and its description and
tags are its own. Nothing inherits a cloud account's tags, not
its Buckets and not their paths. An `azure` cloud account is an
Azure subscription, and records what every cloud account does
and nothing of its own: the subscription's ID as
`provider_account_id`, with `aws` null. A storage account is
not a cloud account. What is recorded of one is on each of its
containers: its name in the Bucket's `uri`, and `region`,
`account_kind` and `redundancy` in its `pricing_settings`. No
shared access signature, account key, connection string,
tenant or client ID is recorded anywhere, and nothing on an
`azure` cloud account chooses the credentials a read uses
([*Azure containers*](../refreshPath-buckets.md#azure-credentials)).
