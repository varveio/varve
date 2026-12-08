import { KEY, validKey } from "./record/fields";
import type { SizeRange } from "./record/model";
import { quoteValue, sizeText, tagField, tokenizeQuery, valuesTerm, withTerm } from "./record/query";

/**
 * LocationView names a location page's view. Every link the app builds names one; a bare
 * location URL opens the view the person last chose. The whole record at `/` has one list
 * and no view.
 */
export type LocationView = "browse" | "paths" | "overview";

/** MachineView is the one view a machine's page names: `filesystems`, the list of its Filesystems. */
export type MachineView = "filesystems";

export type RecordSort = "path" | "path-desc" | "size" | "size-desc" | "files" | "files-desc" | "observed" | "observed-desc" | "registered" | "registered-desc" | "modified" | "modified-desc";
/** ContentsSort orders a Storage contents read by the provider's listing facts. */
export type ContentsSort = "path" | "path-desc" | "size" | "size-desc" | "modified" | "modified-desc";
/** AttributeSort orders registered paths by one attribute, `a:KEY:asc` or `a:KEY:desc`. */
export type AttributeSort = `a:${string}:${"asc" | "desc"}`;
/** LocationSort is the shared `sort` URL value; each list admits only its own orders. */
export type LocationSort = RecordSort | ContentsSort | AttributeSort;
export type RecordSearch = {
  /** A machine filter for the whole record: a machine name or a reserved token in `storage/machines.ts`. */
  machine?: string;
  path?: string;
  /** The query, in Varve's search syntax (`record/query.ts`), sent as `PathFilter.query`. */
  q?: string;
  refresh?: string;
  sort?: LocationSort;
  /** Legacy URL parameter, ignored by Browse. */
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
} & { [key: `dt.${string}` | `o.${string}`]: string | undefined };

export class StoragePathURLParseError extends Error {}

// `contents` and `registered` were Browse's earlier names; links that use them open Browse.
function parseLocationView(value: unknown): LocationView | undefined {
  if (value === "paths") return "paths";
  if (value === "overview") return "overview";
  if (value === "browse" || value === "contents" || value === "registered") return "browse";
  return undefined;
}

export function parseRecordSearch(search: Record<string, unknown>): RecordSearch {
  const text = (value: unknown) => typeof value === "string" && value.trim() ? value : undefined;
  const list = (value: unknown) => {
    if (Array.isArray(value)) return value.filter((item): item is string => typeof item === "string" && Boolean(item));
    return text(value)?.split(",").filter(Boolean);
  };
  // `entries` was this sort's earlier name; links that use it still open.
  const sort = text(search.sort)?.replace(/^entries/, "files");
  const storage = list(search.storage);
  const result: RecordSearch = {
    machine: text(search.machine),
    path: storage?.length === 1 ? text(search.path) : undefined,
    q: foldedQuery(search),
    refresh: canonicalRefresh(search.refresh),
    sort: recordSort(sort) ?? contentsSort(sort) ?? (parseAttributeSort(sort) ? sort as AttributeSort : undefined),
    source: search.source === "live" ? "live" : undefined,
    storage: storage?.length ? storage.join(",") : undefined,
    view: search.view === "filesystems" ? "filesystems" : parseLocationView(search.view),
    inventory: text(search.inventory),
    measure: typeof search.measure === "string" && /^(?:size|files|cost|paths|a:[a-z0-9][a-z0-9._-]*:(?:sum|avg|max|min))$/.test(search.measure) ? search.measure : undefined,
    group: tagToken(search.group),
    across: tagToken(search.group) ? tagToken(search.across) : undefined,
    // The router reads `cols=2024` as a number; a key is kept as its text.
    cols: text(scalarText(search.cols)),
  };

  for (const [name, value] of Object.entries(search)) {
    // An overview filter's empty value means "no value", so it is kept.
    if (name.startsWith("o.") && (typeof value === "string" || typeof value === "number")) {
      result[name as `o.${string}`] = String(value);
      continue;
    }
    if (!name.startsWith("dt.")) continue;
    const values = list(value);
    if (values?.length) result[name as `dt.${string}`] = values.join(",");
  }

  return result;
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
 * legacyTerms are the filters earlier addresses carried as parameters, written as query terms:
 * `t.KEY=a,b` is `KEY:a,b`, `missing=K` is `-K:*`, `size=lo..hi` is `size:>=lo size:<hi`, a time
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
  const tagTerm = (key: string, value: unknown) => {
    // The router reads `t.KEY=2024` as a number, and a repeated parameter as a list.
    const values = (Array.isArray(value) ? value : [value]).map(scalarText).flatMap((item) => typeof item === "string" ? item.split(",") : []).filter(Boolean).map(decodeTagValue);
    if (validKey(key) && values.length) terms.push(valuesTerm(tagField(key), values));
  };
  for (const [name, value] of Object.entries(search)) if (name.startsWith("t.")) tagTerm(name.slice(2), value);
  if (typeof search.tag === "string" && !(`t.${search.tag}` in search)) tagTerm(search.tag, search.value);
  for (const key of typeof search.missing === "string" ? search.missing.split(",") : []) {
    if (validKey(key)) terms.push(`-${tagField(key)}:*`);
  }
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

/** scalarText is a number or boolean the router read from the URL as its text, and anything else as it is. */
function scalarText(value: unknown) {
  return typeof value === "number" || typeof value === "boolean" ? String(value) : value;
}

/** tagToken keeps a `t:KEY` field token naming a tag key, as the Group lens takes them. */
function tagToken(value: unknown) {
  return typeof value === "string" && value.startsWith("t:") && validKey(value.slice(2)) ? value : undefined;
}

const ATTRIBUTE_SORT = new RegExp(`^a:(${KEY}):(asc|desc)$`);

/** parseAttributeSort reads an attribute order; the direction is the last segment, so a key may end in `-desc`. */
export function parseAttributeSort(value: unknown): { key: string; dir: "asc" | "desc" } | undefined {
  const match = typeof value === "string" ? ATTRIBUTE_SORT.exec(value) : null;
  return match ? { key: match[1], dir: match[2] as "asc" | "desc" } : undefined;
}

/** recordSort narrows a URL sort to the registered-path lists' built-in orders. */
export function recordSort(sort: unknown): RecordSort | undefined {
  return sort === "path" || sort === "path-desc" || sort === "size" || sort === "size-desc" || sort === "files" || sort === "files-desc" || sort === "observed" || sort === "observed-desc" || sort === "registered" || sort === "registered-desc" || sort === "modified" || sort === "modified-desc" ? sort : undefined;
}

/** contentsSort narrows a URL sort to Storage contents' orders. */
export function contentsSort(sort: unknown): ContentsSort | undefined {
  return sort === "path" || sort === "path-desc" || sort === "size" || sort === "size-desc" || sort === "modified" || sort === "modified-desc" ? sort : undefined;
}

export function recordStorageIDs(search: RecordSearch) {
  return search.storage?.split(",").filter(Boolean);
}

// A `t.KEY` parameter joins its values with commas, so a literal comma (and the escape
// character itself) inside a value is escaped; values without either keep their plain form.
function encodeTagValue(value: string) {
  return value.replaceAll("%", "%25").replaceAll(",", "%2C");
}

function decodeTagValue(value: string) {
  return value.replace(/%2C/gi, ",").replaceAll("%25", "%");
}

/**
 * recordDirectTagFilters reads the URL's tags set directly on each path, `dt.KEY=a,b`. A name whose
 * KEY is not a key is left out, as its text would be read into the query.
 */
export function recordDirectTagFilters(search: RecordSearch) {
  // A null prototype keeps a key such as `constructor` from reading as one of Object's.
  const tags: Record<string, string[]> = Object.create(null);
  for (const [name, value] of Object.entries(search)) {
    if (name.startsWith("dt.") && validKey(name.slice(3)) && value) tags[name.slice(3)] = String(value).split(",").filter(Boolean).map(decodeTagValue);
  }
  return tags;
}

/** withRecordDirectTags sets the URL's direct tag predicates. */
export function withRecordDirectTags(search: RecordSearch, tags: Record<string, string[]>): RecordSearch {
  const result = Object.fromEntries(Object.entries(search).filter(([name]) => !name.startsWith("dt."))) as RecordSearch;
  for (const [key, values] of Object.entries(tags)) {
    if (values.length) result[`dt.${key}`] = values.map(encodeTagValue).join(",");
  }
  return result;
}

/** withQuery sets the URL's query, `q`; text of only spaces is no query. */
export function withQuery(search: RecordSearch, text: string): RecordSearch {
  return { ...search, q: text.trim() ? text : undefined };
}

/** RESOLUTIONS are the timeline units a person can choose; absent means the server chooses. */
export const RESOLUTIONS = ["hour", "day", "week", "month", "quarter", "year"] as const;

export type Resolution = typeof RESOLUTIONS[number];

/**
 * OverviewFilters narrows every panel of a storage overview; absent fields do not filter.
 * resolution is not a filter: it sets the unit of the Last modified timeline.
 */
export type OverviewFilters = {
  /** An empty value keeps files with no value of that key. */
  tags: { key: string; value: string }[];
  size?: string;
  /** RFC 3339 instants: files modified from modifiedFrom up to, not including, modifiedBefore. */
  modifiedFrom?: string;
  modifiedBefore?: string;
  /** An empty value keeps files with no extension. */
  type?: string;
  resolution?: Resolution;
};

/** overviewFilters reads the overview's `o.` URL parameters. */
export function overviewFilters(search: RecordSearch): OverviewFilters {
  const tags: OverviewFilters["tags"] = [];
  for (const [name, value] of Object.entries(search)) {
    if (name.startsWith("o.t.") && value !== undefined) tags.push({ key: name.slice(4), value: String(value) });
  }
  tags.sort((left, right) => left.key.localeCompare(right.key));

  const resolution = RESOLUTIONS.find((value) => value === search["o.res"]);

  return {
    tags,
    size: search["o.size"],
    modifiedFrom: validRFC3339Instant(search["o.from"]),
    modifiedBefore: validRFC3339Instant(search["o.before"]),
    type: search["o.type"],
    resolution,
  };
}

/** askedOverviewFilters are the `o.` URL parameters an address carries, each as its name and value. */
export function askedOverviewFilters(search: RecordSearch): [string, string][] {
  return Object.entries(search).filter((entry): entry is [string, string] => entry[0].startsWith("o.") && entry[1] !== undefined);
}

/** withOverviewFilter sets one `o.` URL parameter, or clears it when value is undefined. */
export function withOverviewFilter(search: RecordSearch, name: `o.${string}`, value: string | undefined): RecordSearch {
  const result = { ...search };
  if (value === undefined) delete result[name];
  else result[name] = value;

  return result;
}

/** withoutOverviewFilters clears every overview filter. */
export function withoutOverviewFilters(search: RecordSearch): RecordSearch {
  return Object.fromEntries(Object.entries(search).filter(([name]) => !name.startsWith("o."))) as RecordSearch;
}

/**
 * browseState keeps what Browse carries while walking: its sort and the Bucket's
 * selected inventory, which belongs to the whole location rather than to one view.
 */
export function browseState(search: RecordSearch): RecordSearch {
  return { inventory: search.inventory, sort: search.sort, view: "browse" };
}

const CHOSEN_VIEW = "varve.location.view";

/**
 * chosenView reads the view the person last chose with the view control: this storage's, else,
 * with `anywhere`, the last chosen anywhere. Storage that cannot be read simply has no choice.
 */
export function chosenView(storageID: string, anywhere = true): LocationView | undefined {
  try {
    return parseLocationView(window.localStorage.getItem(`${CHOSEN_VIEW}.${storageID}`) ?? (anywhere ? window.localStorage.getItem(CHOSEN_VIEW) : null));
  } catch {
    return undefined;
  }
}

/** rememberChosenView records a deliberate choice of view; arriving by a link is not one. */
export function rememberChosenView(storageID: string, view: LocationView) {
  try {
    window.localStorage.setItem(`${CHOSEN_VIEW}.${storageID}`, view);
    window.localStorage.setItem(CHOSEN_VIEW, view);
  } catch {
    // The page works without the preference.
  }
}

/** overviewState keeps what the overview carries while walking: the view, its filters and measure, and the selected inventory. */
export function overviewState(search: RecordSearch): RecordSearch {
  const filters = Object.fromEntries(Object.entries(search).filter(([name]) => name.startsWith("o.")));

  return { ...filters, inventory: search.inventory, measure: search.measure, view: "overview" };
}

/** pathsState keeps what Registered paths carries while walking up: the view, its search, filters and sort. */
/**
 * withoutFilters is a location's search with every filter cleared, its query, machine and legacy
 * filters: what it shows and how, and the inventory it reads, are kept.
 */
export function withoutFilters(search: RecordSearch): RecordSearch {
  return { across: search.across, cols: search.cols, group: search.group, inventory: search.inventory, measure: search.measure, sort: search.sort, view: search.view };
}

export function pathsState(search: RecordSearch): RecordSearch {
  const kept = Object.fromEntries(Object.entries(search).filter(([name]) => !name.startsWith("o.") && name !== "source"));

  return { ...kept, view: "paths" };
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
  const refresh = canonicalRefresh(search.refresh);
  if (refresh) parameters.set("refresh", refresh);
  if (search.sort && search.sort !== "path") parameters.set("sort", search.sort);
  for (const [name, value] of Object.entries(search).sort(([left], [right]) => left.localeCompare(right))) {
    if (name.startsWith("dt.") && value) parameters.set(name, String(value));
    if (name.startsWith("o.") && value !== undefined) parameters.set(name, routerSafeValue(String(value)));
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
  const query = parameters.toString();
  return query ? `${base}?${query}` : base;
}

const refreshOrder = ["unrefreshed", "missing", "partial", "full"] as const;

function canonicalRefresh(value: unknown): string | undefined {
  const values = (Array.isArray(value) ? value : [value])
    .filter((item): item is string => typeof item === "string")
    .flatMap((item) => item.split(","));
  const selected = new Set(values.map((item) => item.trim()));
  const canonical = refreshOrder.filter((item) => selected.has(item));
  return canonical.length ? canonical.join(",") : undefined;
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
