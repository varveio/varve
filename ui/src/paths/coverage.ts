import type { Path, RefreshResult } from "../api/v1/paths";
import { type Exclusions, pathRowFromRegistration } from "../explorer/legacyRows";

/**
 * readGaps is what a refresh could not open, from its exclusions: the entries it could not open,
 * `permission_denied` and `io_error` together, and whether it stopped at its limit. Volumes
 * mounted inside and symlinks not followed are by design and not gaps.
 */
export function readGaps(exclusions: Exclusions | null | undefined) {
  const counted = (key: keyof Exclusions) => Number(exclusions?.[key] ?? 0);

  return { stopped: counted("budget") > 0, unopened: counted("permission_denied") + counted("io_error") };
}

/**
 * refreshedExclusions are the exclusions an api/v1 refresh's own read of `path` left: those of
 * the path's new observation, or none when the refresh kept the observation it had.
 */
export function refreshedExclusions(result: RefreshResult, path: string): Exclusions | null {
  if (result.unchanged.some((kept) => kept.path === path)) return null;

  const refreshed = result.registration;
  return refreshed ? pathRowFromRegistration(refreshed).exclusions : null;
}
