# checkStorage: rules

The read is that of [`checkNewStorage`](checkNewStorage.md), with the recorded options, cloud account and access.

The operation refuses what a live read of the Bucket refuses: a Bucket with `live_listing` off, and one that only the client reads. A Filesystem of a machine is refused with `INVALID_REQUEST` and the `field` `storage`. A remote or import-only Filesystem is refused with `STORAGE_NOT_LISTABLE`.
