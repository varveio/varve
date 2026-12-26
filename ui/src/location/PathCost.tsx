import type { PathUsage } from "../api/v1/usage";
import type { PathRow } from "../explorer/legacyRows";
import { utcTime } from "../paths/RelativeTime";

/**
 * A registered path of a Bucket has a cost line in `varve show` read from the inventory in use
 * (`getUsage`). Where that inventory lists nothing at the path and the path's own record is newer,
 * the inventory's zero is no figure for it: the cost is not known, and show says why.
 */

/** UnlistedCost is why a path's cost is not known: registered, or measured, after an inventory that lists nothing there. */
export type UnlistedCost = "registered" | "measured";

/** nanos reads an RFC 3339 instant as nanoseconds since the epoch, keeping the digits Date drops. */
function nanos(value: string) {
  const fraction = /\.(\d+)/.exec(value)?.[1] ?? "";
  const seconds = Math.floor(Date.parse(value.replace(/\.\d+/, "")) / 1000);
  return BigInt(seconds) * 1_000_000_000n + BigInt(fraction.padEnd(9, "0").slice(0, 9) || "0");
}

/** after says the instant `left` is later than `right`. */
function after(left: string, right: string) {
  return nanos(left) > nanos(right);
}

/**
 * unlistedCost says why show knows no cost for `row`, a registered path, from `usage`, the
 * inventory's answer at it: the inventory lists nothing there (no `kind`) and the path was
 * registered, or relinked, after the inventory and never refreshed, or its stored observation,
 * which found something, is newer than the inventory. It is undefined where the cost is known.
 */
export function unlistedCost(usage: Pick<PathUsage, "kind" | "current_through">, row: Pick<PathRow, "kind" | "current_through" | "registered_at">): UnlistedCost | undefined {
  if (usage.kind !== null) return undefined;
  if (row.kind === null) return row.current_through === null && row.registered_at !== null && after(row.registered_at, usage.current_through) ? "registered" : undefined;
  return row.kind !== "absent" && row.current_through !== null && after(row.current_through, usage.current_through) ? "measured" : undefined;
}

/** UnlistedCostNote says, as show's Cost line says, that a path's cost is not known and why, with no command, as show gives none. */
export function UnlistedCostNote({ reason, usage }: { reason: UnlistedCost; usage: Pick<PathUsage, "observed_at"> }) {
  const when = utcTime(usage.observed_at) ?? usage.observed_at;
  return <p aria-label="Cost" className="meta m-0" role="note">Cost not known: the inventory as of {when} lists nothing here, and the path was {reason} after it.</p>;
}
