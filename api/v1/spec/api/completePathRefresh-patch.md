# Refresh patches at a drop-off

A client sends a refresh patch in four requests: `beginPathRefresh` returns a plan with `inventory_base`; `reserveDropOff` with `kind: upload` and `plan_token` returns a handle; `uploadDropOffFile` sends `patch.json` and each part; `completePathRefresh` sends the observations with `handle` and `patch_manifest_digest`.

## Files at the drop-off

The drop-off holds:

- `patch.json`, the Swath patch descriptor (at most 16 MiB);
- each part `patch.json` lists, at its relative path `patches/<sha256>.parquet` (at most 100,000 parts).

Any other file uploaded to the drop-off is ignored during completion. It still counts against the drop-off's byte and file limits and is deleted with the drop-off.
The server copies every part into the inventory before validating its rows and follows no symbolic link or special file.

## Patch checks and refusal reasons

After acquiring the inventory lock (step 10 of [`completePathRefresh`](completePathRefresh.md#the-order-of-the-checks)), the server checks the patch in order.
Each refusal answers `INVALID_REQUEST` with `field` `handle` and the `reason` below, publishes nothing, and leaves the plan unused and the drop-off open.

1. **`patch.json` file.** Missing, not a regular file, or over 16 MiB: `not_a_patch`. SHA-256 differs from `patch_manifest_digest`: `digest_mismatch`.
2. **`patch.json` structure.** Unreadable JSON, `parts` absent or null (an empty list is valid), more than 100,000 parts, a part path other than `patches/<sha256>.parquet`, a missing or malformed part SHA-256, or a duplicate part path: `not_a_patch`.
3. **Version and scope.** Patch built for another base manifest or walking a range other than what a read of this path walks (including walking the parent folder when the path is still a folder): `other_read`. Invalid ranges or places this path's capture mode does not record: `not_a_patch`.
4. **Parts, in the order `patch.json` lists them.** A listed part is missing (or not a regular file): `part_missing` with `details.part`. A listed part's SHA-256 differs from what `patch.json` states: `part_mismatch` with `details.part`.
5. **Rows.** Rows outside the patch's ranges, schema mismatch, unreadable Parquet, or exceeding reader limits or unknown format features: `not_a_patch`.

## Declined patches versus server failures

For a registered path, when the patch itself is valid and the base inventory has not changed, whether a failure declines the patch (publishing observations alone with `inventory_id` null and answering 200) or returns an error depends on its cause:

- **Declined (200, observations alone, reason logged):** The inventory takes no version for this path (exact Bucket key, unsupported endpoint, listing's own output folder, incomplete walk, or a path registered beside the target when replacing the parent folder), the inventory files were removed, or the stored inventory data itself is damaged or incompatible.
- **Error (nothing published, plan unused, drop-off kept):** The inventory lock cannot be taken (`UNAVAILABLE`), disk space runs out (`UNAVAILABLE`), the 30-minute limit expires (408), or a server read or write fails (`INTERNAL`).

For an unregistered folder or prefix, there are no observations to publish alone: a declined patch refuses with `INCOMPLETE_COVERAGE` if the read left something out, or `PATH_NOT_REGISTERED` otherwise.
