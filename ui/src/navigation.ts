import { validKey } from "./record/fields";
import type { SizeRange } from "./record/model";
import { orItems, type QueryToken, quoteValue, SIZE_BAND_TERMS, type SizeBand, sizeText, tagField, tokenizeQuery, valuesTerm, valueTerms, withTerm, withTerms } from "./record/query";
import { parseSort, sortParam } from "./record/sort";

/**
 * LocationView names a location page's view. Every link the app builds names one; a bare
 * location URL opens Registered paths where any path is registered below it, else Files. The
 * whole record at `/` has one list and no view.
 */
export type LocationView = "paths" | "files" | "overview";

/** MachineView is the one view a machine's page names: `filesystems`, the list of its Filesystems. */
export type MachineView = "filesystems";

export type RecordSearch = {
  /** A machine filter for the whole record: a machine name or a reserved token in `storage/machines.ts`. */
  machine?: string;
  path?: string;
  /** The query, in Varve's search syntax (`record/query.ts`), sent as `PathFilter.query`. */
  q?: string;
  /**
   * The list's order as the URL spells it, `-size` (`record/sort.ts`), read with parseSort; absent
   * is the path ascending. Each list admits only its own orders.
   */
  sort?: string;
  /** Legacy URL parameter, ignored by Files. */
  source?: "live";
  storage?: string;
  view?: LocationView | MachineView;
  /** The inventory a resource's inventories page shows; an opaque ID the page round-trips. */
  inventory?: string;
  /**
   * What the Overview measures: `files`, `cost` where the server prices the Bucket, else size. A
   * grouped list also takes `size`, `paths` and `a:KEY:sum|avg|max|min` (`record/group.ts`).
   */
  measure?: string;
  /** The tag key a grouped list's rows are its values of, `t:KEY`; absent lists the paths. */
  group?: string;
  /** The tag key a grouped list's columns are its values of, `t:KEY`. */
  across?: string;
  /** Key columns of Registered paths, `t:KEY` and `a:KEY` in order (`record/fields.ts`). */
  cols?: string;
  /** The tag key whose values the value row shows; absent, the row takes the first key of the key order with a choice here. */
  row?: string;
  /**
   * Registered paths shows its nearest paths level by level, `nest=1`, where it can
   * (`record/nest.ts`); absent is the list. It is the number the router writes back as `1`.
   */
  nest?: 1;
  /** The Overview's query of files, in the same syntax, sent as a usage report's `query`. */
  "o.q"?: string;
} & { [key: `o.${string}`]: string | undefined };

export class StoragePathURLParseError extends Error {}

// `contents` and `registered` were Files' earlier names; links that use them open Files.
function parseLocationView(value: unknown): LocationView | undefined {
  if (value === "paths" || value === "overview") return value;
  if (value === "files" || value === "contents" || value === "registered") return "files";
  return undefined;
}

export function parseRecordSearch(search: Record<string, unknown>): RecordSearch {
  const text = (value: unknown) => typeof value === "string" && value.trim() ? value : undefined;
  const list = (value: unknown) => {
    if (Array.isArray(value)) return value.filter((item): item is string => typeof item === "string" && Boolean(item));
    return text(value)?.split(",").filter(Boolean);
  };
  const sort = parseSort(scalarText(search.sort));
  const storage = list(search.storage);
  const row = scalarText(search.row);
  const result: RecordSearch = {
    machine: text(search.machine),
    path: storage?.length === 1 ? text(search.path) : undefined,
    q: foldedQuery(search),
    sort: sortParam(sort),
    source: search.source === "live" ? "live" : undefined,
    storage: storage?.length ? storage.join(",") : undefined,
    view: search.view === "filesystems" ? "filesystems" : parseLocationView(search.view),
    inventory: text(search.inventory),
    measure: typeof search.measure === "string" && /^(?:size|files|cost|paths|a:[a-z0-9][a-z0-9._-]*:(?:sum|avg|max|min))$/.test(search.measure) ? search.measure : undefined,
    group: tagToken(search.group),
    across: tagToken(search.group) ? tagToken(search.across) : undefined,
    // The router reads `cols=2024` as a number; a key is kept as its text.
    cols: text(scalarText(search.cols)),
    row: validKey(row) ? row : undefined,
    nest: scalarText(search.nest) === "1" ? 1 : undefined,
  };

  for (const [name, value] of Object.entries(search)) {
    if (name.startsWith("o.") && name !== "o.q" && !LEGACY_OVERVIEW.test(name) && (typeof value === "string" || typeof value === "number")) result[name as `o.${string}`] = String(value);
  }
  const overview = foldedOverviewQuery(search);
  if (overview) result["o.q"] = overview;

  return result;
}

/** LEGACY_PARAMETER names a parameter only an earlier address carries: a filter now in the query, or `where`. */
const LEGACY_PARAMETER = /^(?:(?:t|dt|a|ar)\..+|tag|value|missing|refresh|ahas|anot|size|since|modified|registered|refreshed|where)$/;

/** LEGACY_OVERVIEW names the Overview's filters before its query, `o.q`: a tag's value, a size band, a type and a time window. */
const LEGACY_OVERVIEW = /^o\.(?:t\..+|size|type|from|before)$/;

/**
 * legacyAddress says whether an address's query string is spelled as an earlier address was: a
 * filter outside `q`. Such an address is read through parseRecordSearch and written anew once, by
 * recordHref.
 */
export function legacyAddress(searchStr: string) {
  return [...new URLSearchParams(searchStr).keys()].some((name) => LEGACY_PARAMETER.test(name) || LEGACY_OVERVIEW.test(name));
}

/**
 * foldedQuery is the query an address asks: its `q`, with the legacy filter parameters it carries
 * written after it as terms. The router may read an address again with what it read the first
 * time merged in, so a term the query already holds is not added again.
 */
function foldedQuery(search: Record<string, unknown>) {
  // The router reads `q=2024` as a number; the query is kept as its text.
  const query = typeof scalarText(search.q) === "string" ? scalarText(search.q) as string : "";
  const held = new Set(tokenizeQuery(query).tokens.map((token) => query.slice(token.start, token.end)));
  const text = legacyTerms(search).filter((term) => !held.has(term)).reduce(withTerm, query);
  return text.trim() ? text : undefined;
}

/**
 * foldedOverviewQuery is the files query an address asks the Overview: its `o.q`, with the
 * Overview's legacy filter parameters written after it as terms, each once, as foldedQuery does.
 */
function foldedOverviewQuery(search: Record<string, unknown>) {
  const query = typeof scalarText(search["o.q"]) === "string" ? scalarText(search["o.q"]) as string : "";
  const held = new Set(tokenizeQuery(query).tokens.map((token) => query.slice(token.start, token.end)));
  const text = legacyOverviewTerms(search).filter((term) => !held.has(term)).reduce(withTerm, query);
  return text.trim() ? text : undefined;
}

/** LEGACY_BANDS are the size bands by the labels an earlier Overview address named them by. */
const LEGACY_BANDS: Record<string, SizeBand> = { "0 B": "empty", "<16 KiB": "under_16_kib", "16 KiB-1 MiB": "16_kib_to_1_mib", "1-64 MiB": "1_mib_to_64_mib", ">=64 MiB": "64_mib_and_over" };

/**
 * legacyOverviewTerms are the filters an earlier Overview address carried, written as terms of its
 * files query: `o.t.KEY=v` is `KEY:v` and an empty value `-KEY:*`, `o.size` a band's terms by its
 * label or key, `o.type=bam` is `ext:bam` and an empty one `-ext:*`, and `o.from` and `o.before`
 * are `modified:>=FROM` and `modified:<BEFORE`. What the query cannot say is left out: a key
 * outside the key grammar, a size that names no band, a time that is not an RFC 3339 instant.
 */
function legacyOverviewTerms(search: Record<string, unknown>): string[] {
  const terms: string[] = [];
  const tags = Object.keys(search).filter((name) => name.startsWith("o.t.")).sort();
  for (const name of tags) {
    const value = scalarText(search[name]);
    if (validKey(name.slice(4)) && typeof value === "string") terms.push(...valueTerms(tagField(name.slice(4)), value));
  }
  const size = scalarText(search["o.size"]);
  const band = typeof size === "string" ? LEGACY_BANDS[size] ?? (size in SIZE_BAND_TERMS ? size as SizeBand : undefined) : undefined;
  if (band) terms.push(...SIZE_BAND_TERMS[band]);
  const type = scalarText(search["o.type"]);
  if (typeof type === "string") terms.push(...valueTerms("ext", type));
  const from = validRFC3339Instant(search["o.from"]);
  if (from) terms.push(`modified:>=${from}`);
  const before = validRFC3339Instant(search["o.before"]);
  if (before) terms.push(`modified:<${before}`);

  return terms;
}

/**
 * legacyTerms are the filters earlier addresses carried as parameters, written as query terms:
 * `t.KEY=a,b` is `KEY:a,b`, `dt.KEY=a,b` is `direct:KEY:a,b`, `missing=K` is `-K:*`, `refresh=unrefreshed,missing`
 * is `refresh:never,absent`, `size=lo..hi` is `size:>=lo size:<hi`, a time
 * window is `modified:<now-90d` or `registered:>=now-7d`, `since` is `registered:>=INSTANT`, and
 * the attribute conditions `a.KEY`, `ar.KEY`, `ahas` and `anot` are `@KEY:v`, `@KEY:>=lo @KEY:<hi`,
 * `@KEY:*` and `-@KEY:*`.
 * Every address is read through it, so links and pinned views made before the query keep their
 * meaning, and are written anew in the query's terms when next saved. A window's `from..to` named
 * days in the browser's time zone; a query's date is a day in UTC, so such a link now names the
 * UTC days. A parameter the query cannot say is left out, as it was ignored or refused before: a
 * key outside the key grammar, a window or size not in its form, and `where`, which is no longer read.
 */
function legacyTerms(search: Record<string, unknown>): string[] {
  const terms: string[] = [];
  const tagTerm = (key: string, value: unknown, direct = "") => {
    const values = listText(value).map(decodeTagValue);
    if (validKey(key) && values.length) terms.push(valuesTerm(direct + tagField(key), values));
  };
  for (const [name, value] of Object.entries(search)) if (name.startsWith("t.")) tagTerm(name.slice(2), value);
  if (typeof search.tag === "string" && !(`t.${search.tag}` in search)) tagTerm(search.tag, search.value);
  for (const [name, value] of Object.entries(search)) if (name.startsWith("dt.")) tagTerm(name.slice(3), value, "direct:");
  for (const key of typeof search.missing === "string" ? search.missing.split(",") : []) {
    if (validKey(key)) terms.push(`-${tagField(key)}:*`);
  }
  const refresh = new Set(listText(search.refresh).map((state) => state.trim()));
  const states = Object.entries(REFRESH_WORDS).filter(([state]) => refresh.has(state)).map(([, word]) => word);
  if (states.length) terms.push(`refresh:${states.join(",")}`);
  // Attribute conditions: `a.KEY=v1,v2`, `ar.KEY=lo..hi`, and key lists `ahas` and `anot`.
  for (const [name, raw] of Object.entries(search)) {
    const value = scalarText(raw);
    if (typeof value !== "string") continue;
    if (name.startsWith("a.") && validKey(name.slice(2))) {
      const values = value.split(",").filter(Boolean).map(decodeTagValue);
      if (values.length) terms.push(valuesTerm(`@${name.slice(2)}`, values));
    }
    const range = name.startsWith("ar.") && validKey(name.slice(3)) ? /^(.*?)\.\.(.*)$/.exec(value) : null;
    if (range?.[1]) terms.push(`@${name.slice(3)}:>=${quoteValue(range[1])}`);
    if (range?.[2]) terms.push(`@${name.slice(3)}:<${quoteValue(range[2])}`);
  }
  for (const [name, negated] of [["ahas", ""], ["anot", "-"]] as const) {
    const keys = scalarText(search[name]);
    for (const key of typeof keys === "string" ? keys.split(",") : []) if (validKey(key)) terms.push(`${negated}@${key}:*`);
  }

  const size = parseSizeRange(search.size);
  if (size?.gte !== undefined) terms.push(`size:>=${sizeText(size.gte)}`);
  if (size?.lt !== undefined) terms.push(`size:<${sizeText(size.lt)}`);

  const since = validRFC3339Instant(search.since);
  if (since) terms.push(`registered:>=${since}`);
  for (const field of ["registered", "refreshed", "modified"] as const) {
    if (field === "registered" && since) continue;
    const value = search[field];
    const relative = typeof value === "string" ? /^(within-|older-)?(\d{1,4}[hd])$/.exec(value) : null;
    if (relative) {
      terms.push(`${field}:${relative[1] === "older-" ? "<" : ">="}now-${relative[2]}`);
      continue;
    }
    const range = parseDateRange(value);
    if (range?.from) terms.push(`${field}:>=${range.from}`);
    if (range?.to) terms.push(`${field}:<=${range.to}`);
  }

  return terms;
}

/** parseDateRange reads `from..to` with inclusive dates, either side optional. */
function parseDateRange(value: unknown): { from?: string; to?: string } | undefined {
  const match = typeof value === "string" ? /^(\d{4}-\d{2}-\d{2})?\.\.(\d{4}-\d{2}-\d{2})?$/.exec(value) : null;
  if (!match) return undefined;

  const [, from, to] = match;
  if (!from && !to) return undefined;
  if ((from && !validCalendarDate(from)) || (to && !validCalendarDate(to))) return undefined;
  if (from && to && from > to) return undefined;

  return { from, to };
}

/** REFRESH_WORDS are the legacy `refresh` parameter's states and the query's words for them, in the query's order. */
const REFRESH_WORDS = { unrefreshed: "never", missing: "absent", partial: "truncated", full: "full" };

/** listText reads a parameter of values joined by commas; the router reads `t.KEY=2024` as a number, and a repeated parameter as a list. */
function listText(value: unknown) {
  return (Array.isArray(value) ? value : [value]).map(scalarText).flatMap((item) => typeof item === "string" ? item.split(",") : []).filter(Boolean);
}

/** scalarText is a number or boolean the router read from the URL as its text, and anything else as it is. */
function scalarText(value: unknown) {
  return typeof value === "number" || typeof value === "boolean" ? String(value) : value;
}

/** tagToken keeps a `t:KEY` field token naming a tag key, as the Group lens takes them. */
function tagToken(value: unknown) {
  return typeof value === "string" && value.startsWith("t:") && validKey(value.slice(2)) ? value : undefined;
}

export function recordStorageIDs(search: RecordSearch) {
  return search.storage?.split(",").filter(Boolean);
}

// A `t.KEY` parameter joined its values with commas, so a literal comma (and the escape
// character itself) inside a value was escaped; values without either kept their plain form.
function decodeTagValue(value: string) {
  return value.replace(/%2C/gi, ",").replaceAll("%25", "%");
}

/** withQuery sets the URL's query, `q`; text of only spaces is no query. */
export function withQuery(search: RecordSearch, text: string): RecordSearch {
  return { ...search, q: text.trim() ? text : undefined };
}

/** RESOLUTIONS are the timeline units a person can choose; absent means the server chooses. */
export const RESOLUTIONS = ["hour", "day", "week", "month", "quarter", "year"] as const;

export type Resolution = typeof RESOLUTIONS[number];

/**
 * OverviewFilters narrows every panel of a storage overview: its files query, `o.q`, empty for all
 * files. resolution is not a filter: it sets the unit of the Last modified timeline.
 */
export type OverviewFilters = { query: string; resolution?: Resolution };

/** overviewFilters reads the Overview's query and timeline unit from its URL parameters. */
export function overviewFilters(search: RecordSearch): OverviewFilters {
  return { query: search["o.q"] ?? "", resolution: RESOLUTIONS.find((value) => value === search["o.res"]) };
}

/** withOverviewQuery sets the Overview's query, `o.q`; text of only spaces is no query. */
export function withOverviewQuery(search: RecordSearch, text: string): RecordSearch {
  return { ...search, "o.q": text.trim() ? text : undefined };
}

/**
 * filesState keeps what Files carries while walking: its sort and the Bucket's selected
 * inventory, which belongs to the whole location rather than to one view.
 */
export function filesState(search: RecordSearch): RecordSearch {
  return { inventory: search.inventory, sort: search.sort, view: "files" };
}

/** overviewState keeps what the Overview carries while walking: the view, its query, timeline unit and measure, the selected inventory, and the paths query, which waits for Registered paths. */
export function overviewState(search: RecordSearch): RecordSearch {
  const filters = Object.fromEntries(Object.entries(search).filter(([name]) => name.startsWith("o.")));

  return { ...filters, inventory: search.inventory, measure: search.measure, q: search.q, view: "overview" };
}

/**
 * withoutFilters is a location's search with Registered paths' filters cleared, its query, machine
 * and legacy filters: what it shows and how, the inventory it reads, and the Overview's own query
 * and timeline unit are kept.
 */
export function withoutFilters(search: RecordSearch): RecordSearch {
  return { across: search.across, cols: search.cols, group: search.group, inventory: search.inventory, measure: search.measure, nest: search.nest, "o.q": search["o.q"], "o.res": search["o.res"], row: search.row, sort: search.sort, view: search.view };
}

/** pathsState keeps what Registered paths carries while walking up: the view, its search, filters and sort, and the Overview's filters, which wait for it. */
export function pathsState(search: RecordSearch): RecordSearch {
  return { ...search, source: undefined, view: "paths" };
}

/**
 * tagsOnly says whether every condition of a query is on a tag's effective value, which a file
 * reads as a registered path does: `KEY:…` and `-KEY:…`, and groups of them, `-( … )` and OR
 * across keys among them. A `direct:` tag, an attribute, a built-in field or free text is not.
 */
function tagsOnly(text: string): boolean {
  const { tokens, problem } = tokenizeQuery(text);
  const items = orItems(text) ?? tokens;
  return !problem && items.length > 0 && items.every((token) => {
    if (token.kind === "term") return token.on === "tag" && !token.direct;
    const inner = text.slice(token.start, token.end).replace(/^-?\(([^]*)\)$/, "$1");
    return token.kind === "group" && inner !== text && tagsOnly(inner);
  });
}

/**
 * carriedText is a top-level item of `query` as it carries between Registered paths and the
 * Overview, or undefined where it does not: an item of tag terms only, a top level joined by OR
 * going in parentheses wherever it is written.
 */
function carriedText(query: string, token: QueryToken) {
  const text = query.slice(token.start, token.end);
  if (!tagsOnly(text)) return undefined;
  return orItems(text) ? `(${text})` : text;
}

/** carried are the top-level items of a query that carry, each with its text as it carries. */
function carried(query: string) {
  return tokenizeQuery(query).tokens.flatMap((token) => {
    const text = carriedText(query, token);
    return text === undefined ? [] : [{ text, token }];
  });
}

/**
 * withCarried is `target` with the carried terms of `source`: a term in both keeps its place, the
 * target's others go, and the source's others are added at the end.
 */
function withCarried(target: string, source: string) {
  const texts = carried(source).map((term) => term.text);
  const own = carried(target);
  const kept = new Set(own.map((term) => term.text));
  const rest = withTerms(target, own.filter((term) => !texts.includes(term.text)).map((term) => term.token), []);
  return texts.filter((text) => !kept.has(text)).reduce(withTerm, rest);
}

/** uncarriedTerms are the query's top-level items the Overview cannot filter by, as written. */
export function uncarriedTerms(query: string) {
  return tokenizeQuery(query).tokens.filter((token) => carriedText(query, token) === undefined).map((token) => query.slice(token.start, token.end));
}

/**
 * tagsToOverview is the search the Overview tab opens: its files query takes the tag terms of the
 * paths query, and the paths query is kept for Registered paths.
 */
export function tagsToOverview(search: RecordSearch): RecordSearch {
  return withOverviewQuery(search, withCarried(search["o.q"] ?? "", search.q ?? ""));
}

/**
 * tagsToPaths is the search Registered paths opens from the Overview: its paths query takes the
 * tag terms of the files query, and the files query is kept for the Overview.
 */
export function tagsToPaths(search: RecordSearch): RecordSearch {
  return withQuery(search, withCarried(search.q ?? "", search["o.q"] ?? ""));
}

/**
 * routerSafeValue quotes a value the router would otherwise read as JSON, so `true` stays
 * the text `true` and `1e3` stays `1e3` instead of changing or vanishing.
 */
function routerSafeValue(value: string) {
  try {
    JSON.parse(value);
  } catch {
    return value;
  }

  return JSON.stringify(value);
}

/** recordHref encodes record list state onto a location route; the default base is the whole record. */
export function recordHref(search: RecordSearch, base = "/"): string {
  const parameters = new URLSearchParams();
  if (search.view) parameters.set("view", search.view);
  if (search.source) parameters.set("source", search.source);
  if (search.sort) parameters.set("sort", routerSafeValue(search.sort));
  for (const [name, value] of Object.entries(search).sort(([left], [right]) => left.localeCompare(right))) {
    if (name.startsWith("o.") && !LEGACY_OVERVIEW.test(name) && value !== undefined) parameters.set(name, routerSafeValue(String(value)));
  }
  if (search.storage) parameters.set("storage", search.storage);
  if (search.machine) parameters.set("machine", search.machine);
  if (search.path && recordStorageIDs(search)?.length === 1) parameters.set("path", search.path);
  // A query such as `"exit code"` or `2024` is also JSON, which the router would read as such.
  if (search.q) parameters.set("q", routerSafeValue(search.q));
  if (search.inventory) parameters.set("inventory", search.inventory);
  if (search.measure) parameters.set("measure", search.measure);
  if (search.group) parameters.set("group", search.group);
  if (search.group && search.across) parameters.set("across", search.across);
  if (search.cols) parameters.set("cols", routerSafeValue(search.cols));
  if (search.row) parameters.set("row", routerSafeValue(search.row));
  if (search.nest) parameters.set("nest", "1");
  const query = parameters.toString();
  return query ? `${base}?${query}` : base;
}

/** parseSizeRange reads a legacy `size`, `gte..lt` in whole bytes, either side optional and at least one set. */
function parseSizeRange(value: unknown): SizeRange | undefined {
  if (typeof value !== "string") return undefined;

  const match = /^(\d{1,16})?\.\.(\d{1,16})?$/.exec(value);
  if (!match || (!match[1] && !match[2])) return undefined;

  const gte = match[1] ? Number(match[1]) : undefined;
  const lt = match[2] ? Number(match[2]) : undefined;
  // A bound past 2^53 would be silently rounded, changing which paths match.
  if ([gte, lt].some((bound) => bound !== undefined && !Number.isSafeInteger(bound))) return undefined;
  if (gte !== undefined && lt !== undefined && gte >= lt) return undefined;

  return { gte, lt };
}

function validCalendarDate(value: string): boolean {
  const [year, month, day] = value.split("-").map(Number);
  if (month < 1 || month > 12) return false;
  return day >= 1 && day <= new Date(Date.UTC(year, month, 0)).getUTCDate();
}

/** validRFC3339Instant is value when it is an RFC 3339 instant with a real date. */
export function validRFC3339Instant(value: unknown): string | undefined {
  if (typeof value !== "string") return undefined;

  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.exec(value);
  if (!match || !Number.isFinite(Date.parse(value))) return undefined;

  const [, year, month, day] = match;
  const daysInMonth = new Date(Date.UTC(Number(year), Number(month), 0)).getUTCDate();
  if (Number(month) < 1 || Number(month) > 12 || Number(day) < 1 || Number(day) > daysInMonth) return undefined;

  return value;
}

export function filesystemPathSuffix(relativePath: string): string {
  if (relativePath === "") return "";
  if (relativePath.endsWith("/")) throw new StoragePathURLParseError("Filesystem path URL cannot have a trailing slash");
  return relativePath.split("/").map(encodeURIComponent).join("/");
}

/**
 * normalizedComponents reads the components of a Filesystem or machine path from its escaped
 * address, normalized as a path of components is: an empty segment is dropped, `.` names the
 * folder it is in and `..` its parent, literal or percent-encoded alike. What normalization gives
 * no meaning is refused: an encoded slash, an undecodable escape, or a NUL.
 */
function normalizedComponents(escaped: string): string[] {
  const components: string[] = [];
  for (const segment of escaped.split("/")) {
    if (/%2f/i.test(segment)) throw new StoragePathURLParseError("path URL contains an encoded slash");
    let decoded: string;
    try { decoded = decodeURIComponent(segment); } catch { throw new StoragePathURLParseError("path URL contains an invalid escape"); }
    if (decoded.includes("\0")) throw new StoragePathURLParseError("path URL contains an invalid segment");

    if (decoded === "" || decoded === ".") continue;
    if (decoded === "..") components.pop();
    else components.push(decoded);
  }

  return components;
}

/**
 * parseStoragePathname reads the canonical Filesystem path a `/s/<slug or ID>/…` address names,
 * normalized by normalizedComponents; `/s/<slug>` and `/s/<slug>/` are its root.
 */
export function parseStoragePathname(pathname: string, slug: string): string {
  const base = `/s/${encodeURIComponent(slug)}`;
  if (pathname !== base && !pathname.startsWith(`${base}/`)) throw new StoragePathURLParseError("Filesystem URL does not match its slug");
  return normalizedComponents(pathname.slice(base.length)).join("/");
}

/**
 * A Bucket key segment that is empty, `.` or `..` would be collapsed or resolved by the router or
 * the browser, so its address spells it after a raw `;`: `;`, `;.` and `;..`. A literal `;` is
 * always escaped as `%3B`, so these spellings name nothing else. A key's last empty segment is
 * its trailing slash, spelled as one.
 */
const BUCKET_DOT_SEGMENT = /^;\.{0,2}$/;

/**
 * The router writes `[`, `]` and `|` into a link literally and the browser keeps them, so a Bucket
 * address spells them literally too, the one spelling a followed link arrives at.
 */
const ROUTER_LITERAL = /%5B|%5D|%7C/g;

function encodedBucketSegment(segment: string): string {
  if (segment === "" || segment === "." || segment === "..") return `;${segment}`;
  return encodeURIComponent(segment).replace(ROUTER_LITERAL, decodeURIComponent);
}

/** bucketSuffix is the address of a Bucket key, every segment carried literally. */
export function bucketSuffix(prefix: string): string {
  const segments = prefix.split("/");
  const last = segments.length - 1;

  return segments.map((segment, index) => index === last && segment === "" ? "" : encodedBucketSegment(segment)).join("/");
}

/** parseBucketSuffix decodes exactly once and deliberately preserves literal Bucket components. */
export function parseBucketSuffix(suffix: string): string {
  if (suffix === "") return "";
  const segments = suffix.split("/").map((segment) => {
    if (BUCKET_DOT_SEGMENT.test(segment)) return segment.slice(1);
    if (/%2f/i.test(segment)) throw new StoragePathURLParseError("Bucket URL contains an encoded slash");
    try {
      const decoded = decodeURIComponent(segment);
      if (decoded.includes("\0")) throw new StoragePathURLParseError("Bucket URL contains a NUL character");
      return decoded;
    } catch (error) {
      if (error instanceof StoragePathURLParseError) throw error;
      throw new StoragePathURLParseError("Bucket URL contains an invalid escape");
    }
  });
  const prefix = segments.join("/");
  if (bucketSuffix(prefix) !== suffix) throw new StoragePathURLParseError("Bucket URL is not canonical");
  return prefix;
}

export function parseBucketPathname(pathname: string, slug: string): string {
  const base = `/s/${encodeURIComponent(slug)}`;
  if (pathname === base) return "";
  if (!pathname.startsWith(`${base}/`)) throw new StoragePathURLParseError("Bucket URL does not match its slug");
  return parseBucketSuffix(pathname.slice(base.length + 1));
}

/** inventoriesHref addresses a resource's inventories page, optionally with one inventory selected. */
export function inventoriesHref(slug: string, inventory?: string): string {
  return recordHref({ inventory }, `/inventories/${encodeURIComponent(slug)}`);
}

/** ALL_INVENTORIES_HREF is the page of every resource's inventories. */
export const ALL_INVENTORIES_HREF = "/inventories";

/** ADD_STORAGE_HREF is the Add storage page. */
export const ADD_STORAGE_HREF = "/add-storage";

/** SETTINGS_HREF is the page about this installation, which the sidebar's gear opens. */
export const SETTINGS_HREF = "/settings";

/** SETUP_HREF is the page that proposes this machine's mounts as Filesystems. */
export const SETUP_HREF = "/setup";

/** MountedAt is a Filesystem's place: the name of its machine and the absolute path it is registered at. */
export type MountedAt = { machine: string; path: string };

/**
 * MachineAddress names a row of a Filesystem by its machine and an absolute path: `path` is the
 * place above the row, which a link or selector joins with the row's path; with `row`, `path` is
 * the absolute path of the row at `row` itself, a spelling that does not end in the row's path.
 */
export type MachineAddress = MountedAt & { row?: string };

/**
 * StorageAddress is what a link or a copied selector names a storage by: its slug, or a
 * Filesystem's `fs_…` ID, or, for a Filesystem with a machine and no alias, where it is.
 */
export type StorageAddress = string | MachineAddress;

/** machineAddressPath is the absolute path a machine address gives the row at `relativePath`, the path it was made for. */
export function machineAddressPath(address: MachineAddress, relativePath: string) {
  return address.row === undefined ? absolutePath(address.path, relativePath) : address.path;
}

/** pathComponents splits an absolute path into its components; `/` has none. */
export function pathComponents(path: string): string[] {
  return path.split("/").filter(Boolean);
}

/** absolutePath is the absolute path of `relativePath` inside a Filesystem registered at `root`. */
export function absolutePath(root: string, relativePath: string) {
  return `/${[...pathComponents(root), ...pathComponents(relativePath)].join("/")}`;
}

/**
 * machinePathname is the browser address of an absolute path on a machine,
 * `/s/<machine>/<path>`, with each segment percent-encoded; the folder `/` is `/s/<machine>`.
 */
export function machinePathname(machine: string, path: string) {
  const components = pathComponents(path);
  const suffix = components.length ? `/${components.map(encodeURIComponent).join("/")}` : "";

  return `/s/${encodeURIComponent(machine)}${suffix}`;
}

/**
 * parseMachinePathname reads the absolute path a `/s/<machine>/…` address names, normalized by
 * normalizedComponents, so `/s/<machine>` and `/s/<machine>/` are the folder `/`. Each segment is
 * decoded once, so a `:` arrives whether or not it was percent-encoded.
 */
export function parseMachinePathname(pathname: string, machine: string): string {
  const base = `/s/${encodeURIComponent(machine)}`;
  if (pathname !== base && !pathname.startsWith(`${base}/`)) throw new StoragePathURLParseError("Machine URL does not match its name");
  return `/${normalizedComponents(pathname.slice(base.length)).join("/")}`;
}

/** machineHref addresses a machine's page, `/s/<machine>`, which is also its folder `/`. */
export function machineHref(name: string) {
  return machinePathname(name, "/");
}

/**
 * resourceHref addresses a path in a storage: `/s/<slug or ID>/<path>`, or, for an address that
 * is a machine and a path, `/s/<machine>/<absolute path>`.
 */
export function resourceHref(kind: "filesystem" | "bucket", address: StorageAddress, relativePath = "", search: RecordSearch = {}): string {
  const pathname = typeof address === "string" ? storagePathname(kind, address, relativePath) : machinePathname(address.machine, machineAddressPath(address, relativePath));
  return recordHref({ ...search, machine: undefined, path: undefined, storage: undefined }, pathname);
}

function storagePathname(kind: "filesystem" | "bucket", slug: string, relativePath: string) {
  const suffix = kind === "filesystem" ? filesystemPathSuffix(relativePath) : bucketSuffix(relativePath);
  return `/s/${encodeURIComponent(slug)}${relativePath === "" ? "" : `/${suffix}`}`;
}
