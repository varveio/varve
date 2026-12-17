import { useQuery } from "@tanstack/react-query";
import { useCanWrite } from "../app/access";
import type { PathUsage } from "../api/v1/usage";
import type { PathRow } from "../explorer/legacyRows";
import { utcTime } from "../paths/RelativeTime";
import { bucketUncounted, StepStrip, stepFor } from "../record/groupNotes";

/**
 * A registered path of a Bucket has a cost line in `varve show` read from the inventory in use
 * (`getUsage`). Where that inventory lists nothing at the path and the path's own record is newer,
 * the inventory's zero is no figure for it: the cost is not known, and show says why, and how to
 * measure a path registered after the inventory.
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
export function unlistedCost(usage: Pick<PathUsage, "kind" | "observed_at">, row: Pick<PathRow, "kind" | "observed_at" | "registered_at">): UnlistedCost | undefined {
  if (usage.kind !== null) return undefined;
  if (row.kind === null) return row.observed_at === null && row.registered_at !== null && after(row.registered_at, usage.observed_at) ? "registered" : undefined;
  return row.kind !== "absent" && row.observed_at !== null && after(row.observed_at, usage.observed_at) ? "measured" : undefined;
}

/**
 * UnlistedCostNote says, as show's Cost line says, that a path's cost is not known and why, and
 * for a path registered after the inventory the step that gives it figures where one command does
 * (`figuresStep`), but on a read-only server: a refresh where its storage is read live, the refresh
 * writes into its managed inventory and the Bucket's stored figures are counted, which one refresh
 * does not do (`bucketUncounted`). It reads the record, and no listing.
 */
export function UnlistedCostNote({ path, reason, storage, usage }: {
  path: string;
  reason: UnlistedCost;
  storage: { id: string; slug: string | null; live_listing?: boolean; inventory_id?: string | null };
  usage: Pick<PathUsage, "observed_at">;
}) {
  const canWrite = useCanWrite();
  const step = useQuery({
    queryKey: ["figures-step", storage.id, storage.inventory_id ?? null, storage.live_listing ?? false, path],
    queryFn: async ({ signal }) => stepFor(storage, path, false, await bucketUncounted(storage.id, undefined, signal), signal),
    enabled: reason === "registered" && canWrite,
  });
  const when = utcTime(usage.observed_at) ?? usage.observed_at;
  return <div aria-label="Cost" className="path-cost-note" role="note">
    <p className="meta m-0">Cost not known: the inventory as of {when} lists nothing here, and the path was {reason} after it.</p>
    {reason === "registered" && canWrite && step.data && <StepStrip step={step.data} />}
  </div>;
}
