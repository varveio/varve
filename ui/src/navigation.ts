import { validKey } from "./record/fields";
import { orItems, type QueryToken, tokenizeQuery, withTerm, withTerms } from "./record/query";
import { parseSort, sortParam } from "./record/sort";

/**
 * LocationView names a location page's lens: `files` is Inside, the folder's
 * direct contents; `patterns` is Patterns, the shapes its file names repeat; `paths` is Registered
 * paths; `overview` is the Overview. An address spells them `inside`, `patterns`, `paths` and `overview` (VIEW_SPELLING); `usage` is read as `overview`. A bare location URL opens the Overview at a storage's root and Inside below it, unless it asks
 * something of Registered paths. The whole record at `/` has one list and no view.
 */
export type LocationView = "paths" | "files" | "patterns" | "overview";

/** VIEW_SPELLING is how an address spells each lens in `view`. */
const VIEW_SPELLING: Record<LocationView, string> = { files: "inside", overview: "overview", paths: "paths", patterns: "patterns" };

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
   * (`record/nest.ts`); absent is the list.
   */
  nest?: "1";
  /** Registered paths lists the automatic registrations too, `auto=1`; absent leaves them out, as the server does. */
  auto?: "1";
  /** The Overview's query of files, in the same syntax, sent as a usage report's `query`. */
  "o.q"?: string;
  /** The unit of the Overview's Last modified timeline (RESOLUTIONS); absent, the server chooses. */
  "o.res"?: string;
  /**
   * The question the Overview's Ask this record has open: a saved view's slug, or `-` for none;
   * absent, the first is open.
   */
  ask?: string;
};

export class StoragePathURLParseError extends Error {}

// `files`, `contents` and `registered` were Inside's earlier names, and `usage` is another name of the Overview;
// links that use them open the lens that took their place.
function parseLocationView(value: unknown): LocationView | undefined {
  if (value === "paths" || value === "patterns") return value;
  if (value === "usage" || value === "overview") return "overview";
  if (value === "inside" || value === "files" || value === "contents" || value === "registered") return "files";
  return undefined;
}

/**
 * parseSearch reads an address's query string as the router hands it to the pages: each parameter
 * as its text, so `q=2024`, `q=true` and `q="exit code"` stay the text they spell. A repeated
 * parameter keeps its last value.
 */
export function parseSearch(searchStr: string): Record<string, string> {
  return Object.fromEntries(new URLSearchParams(searchStr));
}

/** stringifySearch writes a search back as a query string, `?` and its parameters in order, leaving out those without a value. */
export function stringifySearch(search: Record<string, unknown>): string {
  const parameters = new URLSearchParams();
  // A lens is written as an address spells it, so an address the router rewrites reads as the links do.
  const spelled = (name: string, value: unknown) => name === "view" && typeof value === "string" && Object.hasOwn(VIEW_SPELLING, value) ? VIEW_SPELLING[value as LocationView] : String(value);
  for (const [name, value] of Object.entries(search)) if (value !== undefined && value !== null) parameters.set(name, spelled(name, value));
  const query = parameters.toString();
  return query ? `?${query}` : "";
}

export function parseRecordSearch(search: Record<string, unknown>): RecordSearch {
  const text = (value: unknown) => typeof value === "string" && value.trim() ? value : undefined;
  const sort = parseSort(search.sort);
  const storage = text(search.storage)?.split(",").filter(Boolean);
  const row = search.row;
  return {
    machine: text(search.machine),
    path: storage?.length === 1 ? text(search.path) : undefined,
    q: text(search.q),
    // `path` is kept where it is written: Inside opens largest first where an inventory sizes it, so the name ascending is an order its address spells.
    sort: search.sort === "path" ? "path" : sortParam(sort),
    source: search.source === "live" ? "live" : undefined,
    storage: storage?.length ? storage.join(",") : undefined,
    view: search.view === "filesystems" ? "filesystems" : parseLocationView(search.view),
    inventory: text(search.inventory),
    measure: typeof search.measure === "string" && /^(?:size|files|cost|paths|a:[a-z0-9][a-z0-9._-]*:(?:sum|avg|max|min))$/.test(search.measure) ? search.measure : undefined,
    group: tagToken(search.group),
    across: tagToken(search.group) ? tagToken(search.across) : undefined,
    cols: text(search.cols),
    row: typeof row === "string" && validKey(row) ? row : undefined,
    nest: search.nest === "1" ? "1" : undefined,
    auto: search.auto === "1" ? "1" : undefined,
    "o.q": text(search["o.q"]),
    "o.res": text(search["o.res"]),
    ask: typeof search.ask === "string" && /^[a-z0-9._-]+$/.test(search.ask) ? search.ask : undefined,
  };
}

/** tagToken keeps a `t:KEY` field token naming a tag key, as the Group lens takes them. */
function tagToken(value: unknown) {
  return typeof value === "string" && value.startsWith("t:") && validKey(value.slice(2)) ? value : undefined;
}

export function recordStorageIDs(search: RecordSearch) {
  return search.storage?.split(",").filter(Boolean);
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

/** patternsState keeps what Patterns carries while walking: the view and the selected inventory. */
export function patternsState(search: RecordSearch): RecordSearch {
  return { inventory: search.inventory, view: "patterns" };
}

/** overviewState keeps what the Overview carries while walking: the view, its query, timeline unit and measure, the selected inventory, and the paths query, which waits for Registered paths. */
export function overviewState(search: RecordSearch): RecordSearch {
  return { inventory: search.inventory, measure: search.measure, "o.q": search["o.q"], "o.res": search["o.res"], q: search.q, view: "overview" };
}

/**
 * withoutFilters is a location's search with Registered paths' filters cleared, its query and
 * machine: what it shows and how, the inventory it reads, and the Overview's own query
 * and timeline unit are kept.
 */
export function withoutFilters(search: RecordSearch): RecordSearch {
  return { across: search.across, auto: search.auto, cols: search.cols, group: search.group, inventory: search.inventory, measure: search.measure, nest: search.nest, "o.q": search["o.q"], "o.res": search["o.res"], row: search.row, sort: search.sort, view: search.view };
}

/** pathsState keeps what Registered paths carries while walking up: the view, its search, filters and sort, and the Overview's filters, which wait for it. */
export function pathsState(search: RecordSearch): RecordSearch {
  return { ...search, ask: undefined, source: undefined, view: "paths" };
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

/** recordHref encodes record list state onto a location route; the default base is the whole record. */
export function recordHref(search: RecordSearch, base = "/"): string {
  const parameters = new URLSearchParams();
  if (search.view) parameters.set("view", search.view === "filesystems" ? search.view : VIEW_SPELLING[search.view]);
  if (search.source) parameters.set("source", search.source);
  if (search.sort) parameters.set("sort", search.sort);
  if (search["o.q"]) parameters.set("o.q", search["o.q"]);
  if (search["o.res"]) parameters.set("o.res", search["o.res"]);
  if (search.storage) parameters.set("storage", search.storage);
  if (search.machine) parameters.set("machine", search.machine);
  if (search.path && recordStorageIDs(search)?.length === 1) parameters.set("path", search.path);
  if (search.q) parameters.set("q", search.q);
  if (search.inventory) parameters.set("inventory", search.inventory);
  if (search.measure) parameters.set("measure", search.measure);
  if (search.group) parameters.set("group", search.group);
  if (search.group && search.across) parameters.set("across", search.across);
  if (search.cols) parameters.set("cols", search.cols);
  if (search.row) parameters.set("row", search.row);
  if (search.nest) parameters.set("nest", "1");
  if (search.auto) parameters.set("auto", "1");
  if (search.ask) parameters.set("ask", search.ask);
  const query = parameters.toString();
  return query ? `${base}?${query}` : base;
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

/**
 * filesystemPathSuffix is the address of a Filesystem path, each component percent-encoded. A
 * Filesystem folder's address has no final slash, so one a path is written with is left out, as
 * an address that has one is read.
 */
export function filesystemPathSuffix(relativePath: string): string {
  return relativePath.replace(/\/+$/, "").split("/").map(encodeURIComponent).join("/");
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
