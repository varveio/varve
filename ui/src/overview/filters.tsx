import { useRouter } from "@tanstack/react-router";
import { Fragment, useId, useRef } from "react";
import { LocationLink } from "../components/LocationLink";
import { useMediaQuery } from "../lib/use-mobile";
import { overviewState, pathsState, recordHref, type RecordSearch, type Resolution, tagsToPaths, uncarriedTerms, withOverviewQuery, withQuery } from "../navigation";
import { utcDate, utcMonth } from "../paths/RelativeTime";
import { QueryBar, type QueryBarHandle, type QueryFault } from "../record/QueryBar";
import { sizeBytes, tokenizeQuery, withFieldTerms, withoutToken, withRange, withTerm } from "../record/query";

export const NO_VALUE = "No value";
export const NO_EXTENSION = "No extension";

/** readableLabel keeps the API's ASCII band labels readable. */
export function readableLabel(label: string) {
  return label.replace(">=", "≥");
}

/** FilterLinks builds the Overview's links on its own address, each keeping the rest of its query. */
export type FilterLinks = {
  /** The Overview with `terms` in place of its query's own filters on `field`, as a click on a value writes them. */
  filter(field: string, terms: string[]): string;
  /** The Overview narrowed to a range of `modified` or a size, as a click on a bar or a band writes it. */
  range(field: "modified" | "file_size", terms: string[]): string;
  /** The Overview with the timeline in `unit`; undefined lets the server choose. */
  resolution(unit: Resolution | undefined): string;
};

/** filterLinks builds the links of the Overview at the page address `base`, a machine's page included. */
export function filterLinks(search: RecordSearch, base: string): FilterLinks {
  const query = search["o.q"] ?? "";
  const href = (text: string) => recordHref(overviewState(withOverviewQuery(search, text)), base);
  return {
    filter: (field, terms) => href(withFieldTerms(query, field, terms)),
    range: (field, terms) => href(field === "modified" ? withRange(query, field, terms, instantAt) : withRange(query, field, terms, bytesAt, true)),
    resolution: (unit) => recordHref(overviewState({ ...search, "o.res": unit }), base),
  };
}

/** navigateTo opens href; as LocationLink does, a Bucket path with an empty segment keeps native navigation. */
export function navigateTo(router: ReturnType<typeof useRouter>, href: string, replace = false) {
  if (href.split(/[?#]/, 1)[0].includes("//")) window.location[replace ? "replace" : "assign"](href);
  else void router.navigate({ href, replace });
}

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

/** instantAt reads a date or an RFC 3339 instant as nanoseconds since 1970, a date as its first; anything else, as `now-90d`, is undefined. */
function instantAt(value: string) {
  if (!/^\d{4}-\d{2}-\d{2}(?:T|$)/.test(value)) return undefined;
  const { second, fraction } = readInstant(value);
  return Number.isNaN(second.getTime()) ? undefined : BigInt(second.getTime()) * 1_000_000n + BigInt(fraction.padEnd(9, "0").slice(0, 9));
}

/** bytesAt reads a size as the server does. */
function bytesAt(value: string) {
  const bytes = sizeBytes(value);
  return bytes === undefined ? undefined : BigInt(bytes);
}

/** timeValue writes an instant as a query's time: a UTC midnight as its date, which means the same in a bound, else as given. */
export function timeValue(instant: string) {
  return instant.replace(/T00:00:00(?:\.0+)?Z$/, "");
}

/** dayLabel names a UTC calendar day. */
function dayLabel(value: Date) {
  return utcDate(value)!;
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
    if (months === 1) return utcMonth(from);
    if (months === 3 && from.getUTCMonth() % 3 === 0) return `Q${from.getUTCMonth() / 3 + 1} ${from.getUTCFullYear()}`;
    if (months === 12 && from.getUTCMonth() === 0) return String(from.getUTCFullYear());
  }

  return `${dayLabel(from)} – ${dayLabel(new Date(to.getTime() - 1))}`;
}

/** NOT_APPLIED_SHOWN is how many terms the Not applied here line names before `+N`. */
const NOT_APPLIED_SHOWN = 3;

/**
 * NotApplied names the terms of the query the Overview does not filter by, as written: they are of
 * registered paths, which its link opens with the whole query.
 */
function NotApplied({ base, search }: { base: string; search: RecordSearch }) {
  const terms = uncarriedTerms(search.q ?? "");
  if (terms.length === 0) return null;

  return <span className="overview-not-applied">
    Not applied here:{" "}
    {terms.slice(0, NOT_APPLIED_SHOWN).map((term, index) => <Fragment key={index}>{index > 0 && " · "}<code className="font-mono">{term}</code></Fragment>)}
    {terms.length > NOT_APPLIED_SHOWN && ` +${terms.length - NOT_APPLIED_SHOWN}`}
    {terms.length === 1 ? " · it filters registered paths, not files · " : " · they filter registered paths, not files · "}
    <LocationLink className="overview-link" href={recordHref(pathsState(tagsToPaths(search)), base)}>Show them on Registered paths</LocationLink>
  </span>;
}

/** PATHS_FIELDS are the built-in fields a registered path has and a file has not. */
const PATHS_FIELDS = ["path", "files", "registered", "refreshed", "refresh", "automatic", "registration_method"];

/**
 * movedHref is Registered paths with the refused item of the files query moved to its own query,
 * where the item is one a registered path has and a file has not: an attribute, a `direct:` tag,
 * a field of the path, or free text. It is undefined for any other.
 */
export function movedHref(search: RecordSearch, base: string, fault: QueryFault) {
  const query = search["o.q"] ?? "";
  const token = tokenizeQuery(query).tokens.find((each) => each.start <= fault.start && fault.start < each.end);
  if (!token || !(token.kind === "word" || (token.kind === "term" && (token.on === "attribute" || token.direct || PATHS_FIELDS.includes(token.key))))) return undefined;
  const moved = withQuery(withOverviewQuery(search, withoutToken(query, token)), withTerm(search.q ?? "", query.slice(token.start, token.end)));
  return recordHref(pathsState(tagsToPaths(moved)), base);
}

/**
 * OverviewBar is the Overview's search bar over its files query, `o.q`, on the page address
 * `base`: then the server's message about a refused query, which selects the part at fault, and
 * the terms of Registered paths' query that are not applied here.
 */
export function OverviewBar({ base, fault, search }: { base: string; fault?: QueryFault; search: RecordSearch }) {
  const router = useRouter();
  const bar = useRef<QueryBarHandle>(null);
  const problemID = useId();
  const short = useMediaQuery("(max-width: 767px)");
  const moved = fault && movedHref(search, base, fault);

  return <section aria-label="Overview filters" className="record-filters overview-query">
    <div className="record-bar-row">
      <QueryBar
        describedBy={fault ? problemID : undefined}
        fault={fault}
        onApply={(text, { replace }) => navigateTo(router, recordHref(overviewState(withOverviewQuery(search, text)), base), replace)}
        population="files"
        query={search["o.q"] ?? ""}
        ref={bar}
        short={short}
      />
    </div>
    {fault && <p className="query-problem" id={problemID} onClick={() => bar.current?.select(fault.start, fault.end)} role="alert">
      {fault.message}
      {moved && <> · <LocationLink className="overview-link" href={moved}>Filter registered paths by it</LocationLink></>}
    </p>}
    <NotApplied base={base} search={search} />
  </section>;
}
