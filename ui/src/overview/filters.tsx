import type { Measure } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { type OverviewFilters, overviewState, recordHref, type RecordSearch, withOverviewFilter, withoutOverviewFilters } from "../navigation";
import { shareLabel } from "./charts";

export const NO_VALUE = "No value";
export const NO_EXTENSION = "No extension";

/** readableLabel keeps the API's ASCII band labels readable. */
export function readableLabel(label: string) {
  return label.replace(">=", "≥");
}

/** FilterName is one `o.` URL parameter of the Overview. */
export type FilterName = `o.${string}`;

/** FilterLinks builds every filter on the page, on its own address, so each one keeps the others. */
export type FilterLinks = {
  filter(name: FilterName, value: string | undefined): string;
  /** filters sets several parameters in one link, such as both ends of a date range. */
  filters(changes: Partial<Record<FilterName, string | undefined>>): string;
  clear: string;
};

/** filterLinks builds the filters of the Overview at the page address `base`, a machine's page included. */
export function filterLinks(search: RecordSearch, base: string): FilterLinks {
  const filters: FilterLinks["filters"] = (changes) => {
    let changed = search;
    for (const [name, value] of Object.entries(changes)) changed = withOverviewFilter(changed, name as FilterName, value);
    return recordHref(overviewState(changed), base);
  };

  return {
    clear: recordHref(overviewState(withoutOverviewFilters(search)), base),
    filter: (name, value) => filters({ [name]: value }),
    filters,
  };
}

const UTC = "UTC";
const HOUR = 3_600_000;

/**
 * Instant is an RFC 3339 instant read in UTC: its whole second, and the digits of its fraction
 * of a second without trailing zeros, kept as written since a `Date` holds milliseconds only.
 * An offset is whole minutes, so it moves the second and never the fraction.
 */
type Instant = { second: Date; fraction: string };

/** readInstant reads an RFC 3339 instant. */
function readInstant(value: string): Instant {
  const second = new Date(Math.floor(new Date(value).getTime() / 1000) * 1000);
  const fraction = (/\.(\d+)/.exec(value)?.[1] ?? "").replace(/0+$/, "");

  return { fraction, second };
}

/** dayLabel names a UTC calendar day. */
function dayLabel(value: Date) {
  return value.toLocaleDateString(undefined, { day: "numeric", month: "short", timeZone: UTC, year: "numeric" });
}

/** onTheHour says whether an instant starts a UTC hour, with no minute, second or fraction. */
function onTheHour(value: Instant) {
  return value.fraction === "" && value.second.getTime() % HOUR === 0;
}

/** atMidnight says whether an instant starts a UTC day. */
function atMidnight(value: Instant) {
  return onTheHour(value) && value.second.getUTCHours() === 0;
}

/** timeLabel is a UTC instant's time of day, with its seconds and fraction when it has any. */
function timeLabel(value: Instant) {
  const parts = [value.second.getUTCHours(), value.second.getUTCMinutes()];
  if (value.second.getUTCSeconds() !== 0 || value.fraction !== "") parts.push(value.second.getUTCSeconds());
  const fraction = value.fraction === "" ? "" : `.${value.fraction}`;

  return `${parts.map((part) => String(part).padStart(2, "0")).join(":")}${fraction} UTC`;
}

/** instantLabel names a UTC instant: its day, and its time when that is not midnight. */
export function instantLabel(value: string) {
  const instant = readInstant(value);
  if (atMidnight(instant)) return dayLabel(instant.second);

  return `${dayLabel(instant.second)}, ${timeLabel(instant)}`;
}

/**
 * periodLabel names a UTC period from start up to end: a calendar hour, day, week, month,
 * quarter, or year by its usual name, any other span of whole days by its first and last day,
 * and any other span by its two ends, so a name never covers more or less than the period.
 */
export function periodLabel(start: string, end: string) {
  const first = readInstant(start);
  const last = readInstant(end);
  const from = first.second;
  const to = last.second;
  const hours = (to.getTime() - from.getTime()) / HOUR;
  if (hours === 1 && onTheHour(first) && onTheHour(last)) return `${dayLabel(from)}, ${timeLabel(first)}`;
  if (!atMidnight(first) || !atMidnight(last)) return `${instantLabel(start)} up to ${instantLabel(end)}`;
  if (hours === 24) return dayLabel(from);
  if (hours === 168 && from.getUTCDay() === 1) return `Week of ${dayLabel(from)}`;

  const months = (to.getUTCFullYear() - from.getUTCFullYear()) * 12 + to.getUTCMonth() - from.getUTCMonth();
  if (from.getUTCDate() === 1 && to.getUTCDate() === 1) {
    if (months === 1) return from.toLocaleDateString(undefined, { month: "short", timeZone: UTC, year: "numeric" });
    if (months === 3 && from.getUTCMonth() % 3 === 0) return `Q${from.getUTCMonth() / 3 + 1} ${from.getUTCFullYear()}`;
    if (months === 12 && from.getUTCMonth() === 0) return String(from.getUTCFullYear());
  }

  return `${dayLabel(from)} – ${dayLabel(new Date(to.getTime() - 1))}`;
}

/** modifiedLabel names the modification filter for its chip. */
function modifiedLabel(from: string | undefined, before: string | undefined) {
  if (from !== undefined && before !== undefined) return `Modified ${periodLabel(from, before)}`;
  if (before !== undefined) return `Modified before ${instantLabel(before)}`;

  return `Modified since ${instantLabel(from ?? "")}`;
}

/** filterChips are the active filters, each with its name and the link that removes it; the timeline's unit is none. */
export function filterChips(filters: OverviewFilters, links: FilterLinks) {
  const chips = filters.tags.map((tag) => ({ href: links.filter(`o.t.${tag.key}`, undefined), key: `t.${tag.key}`, text: `${tag.key} = ${tag.value === "" ? NO_VALUE : tag.value}` }));
  if (filters.size !== undefined) chips.push({ href: links.filter("o.size", undefined), key: "size", text: `Size ${readableLabel(filters.size)}` });
  if (filters.modifiedFrom !== undefined || filters.modifiedBefore !== undefined) {
    chips.push({ href: links.filters({ "o.before": undefined, "o.from": undefined }), key: "modified", text: modifiedLabel(filters.modifiedFrom, filters.modifiedBefore) });
  }
  if (filters.type !== undefined) chips.push({ href: links.filter("o.type", undefined), key: "type", text: filters.type === "" ? NO_EXTENSION : `Type ${filters.type}` });

  return chips;
}

/**
 * FilterBar is one removable chip for each active filter and a link that clears them all, led,
 * once the read has answered, by the filtered files' share of the size here (`scoped`): of a
 * Filesystem's space on disk, of a Bucket's one size.
 */
export function FilterBar({ filters, kind, links, shown, scoped }: { filters: OverviewFilters; kind: "filesystem" | "bucket"; links: FilterLinks; shown: Measure | undefined; scoped: Measure | undefined }) {
  const chips = filterChips(filters, links);
  if (chips.length === 0) return null;
  const bytes = (part: Measure) => kind === "filesystem" ? part.allocated_bytes : part.size_bytes;

  return <div aria-label="Active filters" className="overview-filters" role="group">
    {shown && scoped && <span>{shareLabel(bytes(shown), bytes(scoped))} of the size here:</span>}
    {chips.map((chip) => <LocationLink aria-label={`Remove filter ${chip.text}`} className="overview-chip" href={chip.href} key={chip.key} title={`Remove ${chip.text}`}>{chip.text} ×</LocationLink>)}
    <LocationLink className="overview-more" href={links.clear}>Clear all</LocationLink>
  </div>;
}
