import type { PathUsage } from "../api/v1/usage";
import type { PathRow } from "../explorer/legacyRows";
import { isAfter, utcTime } from "../paths/RelativeTime";

/**
 * A registered path of a Bucket has a cost line in `varve show` read from the inventory in use
 * (`getUsage`). Where that inventory lists nothing at the path and the path's own record is newer,
 * the inventory's zero is no figure for it: the cost is not known, and show says why.
 */

/** UnlistedCost is why a path's cost is not known: registered, or measured, after an inventory that lists nothing there. */
export type UnlistedCost = "registered" | "measured";

/**
 * unlistedCost says why show knows no cost for `row`, a registered path, from `usage`, the
 * inventory's answer at it: the inventory lists nothing there (no `kind`) and the path was
 * registered, or relinked, after the inventory and never refreshed, or its stored observation,
 * which found something, is newer than the inventory. It is undefined where the cost is known.
 */
export function unlistedCost(usage: Pick<PathUsage, "kind" | "current_through">, row: Pick<PathRow, "kind" | "current_through" | "registered_at">): UnlistedCost | undefined {
  if (usage.kind !== null) return undefined;
  if (row.kind === null) return row.current_through === null && row.registered_at !== null && isAfter(row.registered_at, usage.current_through) ? "registered" : undefined;
  return row.kind !== "absent" && row.current_through !== null && isAfter(row.current_through, usage.current_through) ? "measured" : undefined;
}

/** UnlistedCostNote says, as show's Cost line says, that a path's cost is not known and why, with no command, as show gives none. */
export function UnlistedCostNote({ reason, usage }: { reason: UnlistedCost; usage: Pick<PathUsage, "current_through"> }) {
  const when = utcTime(usage.current_through) ?? usage.current_through;
  return <p aria-label="Cost" className="meta m-0" role="note">Cost not known: the inventory current through {when} lists nothing here, and the path was {reason} after it.</p>;
}
