# getMachineUsage: rules

If the read exceeds the limit on files with several names across the
inventories it reads, it returns `INVENTORY_NOT_USABLE` with
`details.reason` set to `multi_name_limit` and no partial answer.
`storage_id` and `inventory_id` identify the input whose next distinct
file reached the limit.

The filters change neither `inputs`, `observed_at`, `observed_from` nor
`uncounted_filesystems`.

It takes `include` and the filters as `getUsage` does, and they mean what
they mean there; every path of its parts is an absolute path of the machine.
