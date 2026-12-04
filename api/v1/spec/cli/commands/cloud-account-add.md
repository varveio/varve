# varve cloud-account add: rules

The receipt shows the account that Varve added or found in the record.

## Receipt details

Show the returned `cloud_account` as added or as previously recorded, using the lines of `cloud-account show`.
For example, a first `varve cloud-account add 'Lab AWS' --provider aws --slug lab-aws` prints `Added cloud account lab-aws`.
The details begin with `Slug: lab-aws`, `ID: ca_…`, `Name: Lab AWS`, `Provider: aws` and continue in the order of [`cloud-account show`](../../../cli/commands/cloud-account-show.yaml).
