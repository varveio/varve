import { Hint } from "../components/ui/hint";
import type { components } from "../api/v1.gen";
import type { PathUsage } from "../api/v1/usage";
import { formatBytes } from "../paths/metrics";
import { utcDate } from "../paths/RelativeTime";
import type { MeasureKey } from "./charts";

/** Cost is what keeping a set of a Bucket's objects stored costs a month (`EstimatedStorageCost`). */
export type Cost = components["schemas"]["EstimatedStorageCost"];

/** WireCost is a cost as the wire gives it, where none may be null or absent. */
type WireCost = Cost | null | undefined;

const cents = new Intl.NumberFormat(undefined, { currency: "USD", style: "currency" });
const dollars = new Intl.NumberFormat(undefined, { currency: "USD", maximumFractionDigits: 0, style: "currency" });

/** OverviewMeasure is what the Overview measures: size, files, or a priced Bucket's monthly cost. */
export type OverviewMeasure = MeasureKey | "cost";

/** tagsTitle names the Overview's Tags panel by what it measures, apart from a path's own Tags. */
export function tagsTitle(measure: OverviewMeasure) {
  return `Tags by ${measure === "objects" ? "files" : measure === "cost" ? "cost" : "size"}`;
}

/** descending orders two amounts the larger first and an unknown one last. */
export function descending(left: number | bigint | undefined, right: number | bigint | undefined) {
  if (left === undefined || right === undefined) return (left === undefined ? 1 : 0) - (right === undefined ? 1 : 0);

  return left > right ? -1 : left < right ? 1 : 0;
}

/** micros reads the wire's six-place amount exactly, as millionths of a dollar; undefined where nothing was priced. */
export function micros(cost: WireCost) {
  if (!cost || cost.monthly_usd === null) return undefined;

  const [whole, fraction] = cost.monthly_usd.split(".");
  return BigInt(whole) * 1_000_000n + BigInt(fraction);
}

/** priced says whether an Overview names a price line, so its costs carry amounts. */
export function priced(overview: PathUsage | undefined) {
  return (overview?.pricing ?? null) !== null && (overview?.estimated_storage_cost ?? null) !== null;
}

/**
 * boundMicros is a lower bound's amount less one millionth, never below zero: the wire rounds a cost
 * to the millionth, up by as much as half of one, so "1.000000" may have been priced below a dollar
 * (api/v1/spec/cli/output-cost.md#cost-rendering, *Text for people*: a lower bound whose six places end in `.000000` is
 * a dollar less).
 */
function boundMicros(amount: bigint) {
  return amount > 0n ? amount - 1n : 0n;
}

/**
 * usdLabel writes an amount in whole dollars, rounding once, halves away from zero; a lower bound
 * (`bounded`) is a millionth less and rounds down instead, so it stays one. A positive amount below
 * a dollar reads "<$1", and nothing priced reads "—".
 */
function usdLabel(cost: Cost, bounded: boolean) {
  const wire = micros(cost);
  if (wire === undefined) return "—";

  const amount = bounded ? boundMicros(wire) : wire;
  if (amount === 0n && cost.billable_bytes === 0) return dollars.format(0);
  if (amount < 1_000_000n) return bounded ? dollars.format(0) : `<${dollars.format(1)}`;

  return dollars.format(Number((amount + (bounded ? 0n : 500_000n)) / 1_000_000n));
}

/** usdCell is an amount in whole dollars as a table cell shows it, "≥" before a lower bound (`bounded`): "<$1" under a dollar, as UsdText shows it. */
export function usdCell(cost: Cost, bounded: boolean) {
  return `${bounded ? "≥" : ""}${usdLabel(cost, bounded)}`;
}

/** usdExact writes an amount to the cent, rounding once, halves away from zero; a lower bound (`bounded`) is a millionth less and rounds down instead. Under a cent it says so, and `$0.00` only where no byte is billed. */
function usdExact(cost: Cost, bounded: boolean) {
  const wire = micros(cost) ?? 0n;
  const amount = bounded ? boundMicros(wire) : wire;
  // Bytes that are billed cost something, though the wire's six places round it to nothing: zero is said of zero bytes alone.
  if (!bounded && amount < 10_000n && (amount > 0n || cost.billable_bytes > 0)) return `under ${cents.format(0.01)}`;

  return cents.format(Number((amount + (bounded ? 0n : 5_000n)) / 10_000n) / 100);
}

/** exactText is an amount to the cent, "at least" before a lower bound. */
function exactText(cost: Cost, bounded: boolean) {
  return `${bounded ? "at least " : ""}${usdExact(cost, bounded)}`;
}

/**
 * sizeLabel writes a size as formatBytes does, "≥" before a lower bound (`bound`) as the command
 * line marks a cell. An unknown size is a dash.
 */
export function sizeLabel(bytes: number | null, bound: boolean) {
  return bytes === null || !bound ? formatBytes(bytes) : `≥${formatBytes(bytes)}`;
}

/** Sizes are a part's two sizes: the length of its files and, where known, their space on disk. */
type Sizes = { allocated_bytes?: number | null; size_bytes?: number | null };

/** bytesOf is a part's size on the basis, space on disk (`allocated`) or else the length; null where unknown. */
export function bytesOf(part: Sizes, basis: "allocated" | "logical" | "length") {
  return (basis === "allocated" ? part.allocated_bytes : part.size_bytes) ?? null;
}

/**
 * amountOf is a part's amount in the chosen measure, the one place that reads it: its size on the
 * basis, its file count, or its monthly estimate `cost` in dollars; null where it has none.
 */
export function amountOf(part: Sizes & { file_count: number | null }, measure: "bytes" | "objects" | "cost", basis: "allocated" | "logical" | "length", cost?: WireCost) {
  if (measure === "cost") {
    const amount = micros(cost);
    return amount === undefined ? null : Number(amount) / 1e6;
  }

  return measure === "bytes" ? bytesOf(part, basis) : part.file_count;
}

/** filesLabel counts files in words, "≥" before a lower bound. */
export function filesLabel(count: number | null, bound = false) {
  if (count === null) return "—";

  return `${bound ? "≥" : ""}${count.toLocaleString()} ${count === 1 ? "file" : "files"}`;
}

/** costFact is an estimate to the cent per month, for a hover or a phone line; none where nothing was priced. */
export function costFact(cost: WireCost, bounded: boolean) {
  if (!cost || cost.monthly_usd === null) return undefined;

  return `${exactText(cost, bounded)} / month`;
}

/**
 * UsdText shows whole dollars, with "≥" before a lower bound and cents in its hover and accessible
 * name. With `cents` it shows the amount to the cent, as a header line does, "<$0.01" for less.
 */
export function UsdText({ bounded, cents: toCent = false, cost }: { bounded: boolean; cents?: boolean; cost: WireCost }) {
  if (!cost || cost.monthly_usd === null) return <span>—</span>;

  const exact = exactText(cost, bounded);
  return <span title={exact}>
    <span aria-hidden>{bounded ? "≥" : ""}{toCent ? usdExact(cost, bounded).replace("under ", "<") : usdLabel(cost, bounded)}</span>
    <span className="visually-hidden">{exact}</span>
  </span>;
}

/** bounded says whether an estimate is a lower bound: under a truncated listing, or with files it could not price. */
export function bounded(cost: WireCost, truncated: boolean) {
  return truncated || (cost?.unpriced_objects ?? 0) > 0;
}

/** unpricedLabel counts what an estimate could not price: its files and their size, each a lower bound under a truncated listing. */
function unpricedLabel(cost: Cost, truncated: boolean) {
  return `${filesLabel(cost.unpriced_objects, truncated)}, ${sizeLabel(cost.unpriced_bytes, truncated)}`;
}

/**
 * The overview shares the estimate wording in api/v1/spec/cli/commands/show.md#the-cost-line
 * and the exclusions in the cost help topic.
 */
export const costWords = {
  estimate: "Estimated at ",
  estimateEnd: " list prices, in USD; bills and savings may differ.",
  exclusions: "Requests, retrieval, egress, free allowances, discounts and taxes are outside the estimate.",
  tier: "Intelligent-Tiering uses Frequent Access. A colder tier costs less.",
  assumed: "Estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ",
  unpriced: " have no price",
};

function priceListNote(pricing: components["schemas"]["StoragePricing"], assumed: boolean) {
  switch (pricing.service) {
    case "cloudflare-r2":
      return "Estimated at Cloudflare R2 list prices.";
    case "backblaze-b2":
      return "Estimated at Backblaze B2 pay-as-you-go list prices.";
    case "tigris":
      return assumed ? "Estimated at Tigris Global / Single-Region list prices (placement assumed); this Bucket's actual placement may cost more." : null;
    case "aws-s3":
      return assumed ? `${costWords.assumed}.` : null;
    case "azure-blob":
      return assumed ? "Estimated at Azure list prices for a flat namespace; this account's namespace is not known." : null;
    default:
      return null;
  }
}

/** tierMovable is the least size of an Intelligent-Tiering object that can move to a colder access tier. */
const tierMovable = 128 * 1024;

/**
 * tierAssumed says, as the CLI marks a cost `†`, that the classes of an Overview price at Frequent
 * Access at least one Intelligent-Tiering object able to move to a colder tier: one whose class has
 * an amount and whose priced objects average 128 KiB or more.
 */
function tierAssumed(overview: PathUsage) {
  return overview.classes.some((item) => {
    const cost = item.estimated_storage_cost;
    if (item.storage_class !== "INTELLIGENT_TIERING" || !cost || cost.monthly_usd === null) return false;

    if (item.subtree.file_count === null) return false;

    const priced = item.subtree.file_count - cost.unpriced_objects;
    return priced > 0 && cost.billable_bytes >= tierMovable * priced;
  });
}

/**
 * CostNotes says what the Overview's amounts are, in the words `varve show` says them under a
 * cost: the estimate and the day of its prices, that bills and savings may differ,
 * Intelligent-Tiering priced at Frequent Access, the price list used where it is not surely the
 * Bucket's own, and what could not be priced. With no amount, it says only
 * that nothing here could be priced.
 */
export function CostNotes({ name, overview }: { name: string | null; overview: PathUsage }) {
  const notes = costNotes(name, overview);
  if (notes.length === 0) return null;

  return <p className="overview-note">{notes.join(" ")}</p>;
}

/** costNotes are the sentences CostNotes says, which a header's estimate also carries in its hover; none where the read prices nothing. */
export function costNotes(name: string | null, overview: PathUsage): string[] {
  const cost = overview.estimated_storage_cost;
  const pricing = overview.pricing;
  if (!cost) return [];

  // The qualifiers describe an amount; with none, as show omits its cost line, only the unpriced message remains.
  const priced = cost.monthly_usd !== null;
  const listNote = priced && pricing && priceListNote(pricing, cost.price_basis === "assumed");
  const notes = [
    priced && pricing && `${costWords.estimate}${utcDate(pricing.rates_as_of) ?? pricing.rates_as_of}${costWords.estimateEnd}`,
    priced && pricing && costWords.exclusions,
    priced && tierAssumed(overview) && costWords.tier,
    cost.price_basis !== "assumed" && listNote,
    cost.unpriced_objects > 0 && (cost.monthly_usd === null
      ? `Nothing here could be priced${pricing ? "" : `: ${name ?? "this bucket"} has no list price`}.`
      : `${unpricedLabel(cost, overview.coverage === "truncated" && overview.unread_entries_only == null)}${costWords.unpriced}.`),
    cost.price_basis === "assumed" && listNote,
  ].filter((note) => typeof note === "string");
  return notes;
}

/**
 * headerCost is a path's estimated monthly storage cost for its header line, "est. $2.44 / month",
 * to the cent, "at least" before a lower bound: what the inventory in use prices under the path at
 * list prices. Its hover says what the estimate is and leaves out, in CostNotes' words. It is
 * undefined where the read names no price or could price nothing.
 */
export function headerCost(name: string | null, overview: PathUsage | undefined) {
  if (!overview?.subtree || !priced(overview)) return undefined;
  const cost = overview.estimated_storage_cost;
  const fact = costFact(cost, bounded(cost, overview.coverage === "truncated" && overview.unread_entries_only == null));
  if (!fact) return undefined;

  const notes = costNotes(name, overview).join(" ");
  return <Hint title={notes}><span className="header-cost" tabIndex={0}>est. <span className="header-figure">{fact.replace(" / month", "")}</span> / month</span></Hint>;
}
