# relinkPath: rules

Each path written is new to the record: its `registered_at` and
`updated_at` are the time of this call, its `observation` is null, and
its `effective_tags` combine its direct tags with those inherited from
its new ancestors. The record keeps nothing of the old path; only this
answer names it.

In order, the request is refused for:

1. the form of the body;
2. the storage (`STORAGE_NOT_FOUND`);
3. the path: `INVALID_PATH`, then `PATH_IS_ROOT`, then
   `PATH_NOT_REGISTERED`, an automatic registration
   (`Path.registration_method`) being a folder that is not registered;
4. `to_path`: `INVALID_PATH`, by the storage's kind; then
   `INVALID_REQUEST` with the field `to_path` when it is the path
   itself, is above it or is under it, or, in a Bucket, when only
   one of the two ends in `/`;
5. a path that would move and is one of Varve's own ([*Varve's own
   paths*](wire-rules.md#varves-own-paths)): `INVALID_KEY` with the reason `reserved` and the
   first `varve.` key it carries;
6. the look at a path being written: `INVALID_PATH`. The look
   may give `to_path` the spelling it has on disk; check 4's
   `INVALID_REQUEST` (the path itself, above it, under it) is
   then made again on that spelling, and every later check and
   the write use it;
7. `PATH_ALREADY_REGISTERED` when `to_path`, or a path under it,
   is registered, an automatic registration aside. Nothing is merged.

The relink drops the automatic registrations under the path and at or
under `to_path`, which the next `analyzeInventory` with its rules registers
again where they apply.
