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
/** LocationSort is the shared `sort` URL value; each list admits only its own orders. */
export type LocationSort = RecordSort | ContentsSort;
export type RecordSearch = {
  /** A machine filter for the whole record: a machine name or a reserved token in `storage/machines.ts`. */
  machine?: string;
  missing?: string;
  path?: string;
  q?: string;
  refresh?: string;
  /** A registration-time window: a relative preset or a `from..to` local-date range. */
  registered?: string;
  /** A last-refresh window: a relative preset or a `from..to` local-date range. */
  refreshed?: string;
  /** A newest-modification window: a relative preset or a `from..to` local-date range. */
  modified?: string;
  since?: string;
  /** An observed-size range in bytes: `gte..lt`. */
  size?: string;
  sort?: LocationSort;
  /** Legacy URL parameter, ignored by Browse. */
  source?: "live";
  storage?: string;
  view?: LocationView | MachineView;
  /** The inventory a resource's inventories page shows; an opaque ID the page round-trips. */
  inventory?: string;
  /** What the Overview measures: `files`, `cost` where the server prices the Bucket, else size. */
  measure?: "files" | "cost";
} & { [key: `t.${string}` | `dt.${string}` | `o.${string}`]: string | undefined };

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
  const since = validRFC3339Instant(search.since);
  const result: RecordSearch = {
    machine: text(search.machine),
    missing: text(search.missing),
    path: storage?.length === 1 ? text(search.path) : undefined,
    q: text(search.q),
    refresh: canonicalRefresh(search.refresh),
    // One registration-time filter at a time; an explicit since cutoff wins.
    registered: since ? undefined : canonicalTimeWindow(search.registered, registeredPresets),
    refreshed: canonicalTimeWindow(search.refreshed, refreshedPresets),
    modified: canonicalTimeWindow(search.modified, modifiedPresets),
    since,
    size: canonicalSize(search.size),
    sort: recordSort(sort) ?? contentsSort(sort),
    source: search.source === "live" ? "live" : undefined,
    storage: storage?.length ? storage.join(",") : undefined,
    view: search.view === "filesystems" ? "filesystems" : parseLocationView(search.view),
    inventory: text(search.inventory),
    measure: search.measure === "files" || search.measure === "cost" ? search.measure : undefined,
  };

  for (const [name, value] of Object.entries(search)) {
    // An overview filter's empty value means "no value", so it is kept.
    if (name.startsWith("o.") && (typeof value === "string" || typeof value === "number")) {
      result[name as `o.${string}`] = String(value);
      continue;
    }
    if (!(name.startsWith("t.") && name.length > 2) && !(name.startsWith("dt.") && name.length > 3)) continue;
    const values = list(value);
    if (values?.length) result[name as `t.${string}` | `dt.${string}`] = values.join(",");
  }

  const legacyKey = text(search.tag);
  const legacyValue = text(search.value);
  if (legacyKey && legacyValue && !result[`t.${legacyKey}`]) result[`t.${legacyKey}`] = legacyValue;

  return result;
}

/** recordSort narrows a URL sort to the registered-path lists' orders. */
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

function tagFilters(search: RecordSearch, prefix: "t." | "dt.") {
  // A null prototype keeps a key such as `__proto__` an ordinary own key.
  const tags: Record<string, string[]> = Object.create(null);
  for (const [name, value] of Object.entries(search)) {
    if (name.startsWith(prefix) && value) tags[name.slice(prefix.length)] = String(value).split(",").filter(Boolean).map(decodeTagValue);
  }
  return tags;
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
 * chosenView reads the view the person last chose with the view control: this storage's, else
 * the last chosen anywhere. Storage that cannot be read simply has no choice.
 */
export function chosenView(storageID: string): LocationView | undefined {
  try {
    return parseLocationView(window.localStorage.getItem(`${CHOSEN_VIEW}.${storageID}`) ?? window.localStorage.getItem(CHOSEN_VIEW));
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
export function pathsState(search: RecordSearch): RecordSearch {
  const kept = Object.fromEntries(Object.entries(search).filter(([name]) => !name.startsWith("o.") && name !== "source"));

  return { ...kept, view: "paths" };
}

/** recordTagFilters reads effective tag predicates from the URL. */
export function recordTagFilters(search: RecordSearch) { return tagFilters(search, "t."); }

/** recordDirectTagFilters reads direct tag predicates from the URL. */
export function recordDirectTagFilters(search: RecordSearch) { return tagFilters(search, "dt."); }

function withTags(search: RecordSearch, tags: Record<string, string[]>, prefix: "t." | "dt."): RecordSearch {
  const result = Object.fromEntries(Object.entries(search).filter(([name]) => !name.startsWith(prefix))) as RecordSearch;
  for (const [key, values] of Object.entries(tags)) {
    if (values.length) result[`${prefix}${key}`] = values.map(encodeTagValue).join(",");
  }
  return result;
}

/** withRecordTags updates effective tag predicates while preserving direct ones. */
export function withRecordTags(search: RecordSearch, tags: Record<string, string[]>): RecordSearch { return withTags(search, tags, "t."); }

/** withRecordDirectTags updates direct tag predicates while preserving effective ones. */
export function withRecordDirectTags(search: RecordSearch, tags: Record<string, string[]>): RecordSearch { return withTags(search, tags, "dt."); }

/**
 * withRecordTagSource moves one key's values to effective (`t.`) or direct (`dt.`)
 * matching. For one key a direct value is also its path's effective value, so a
 * second predicate on the same key can only repeat or empty the first.
 */
export function withRecordTagSource(search: RecordSearch, key: string, direct: boolean): RecordSearch {
  const tags = recordTagFilters(search);
  const directTags = recordDirectTagFilters(search);
  const moved = [...new Set([...(tags[key] ?? []), ...(directTags[key] ?? [])])];
  if (!moved.length) return search;

  delete tags[key];
  delete directTags[key];
  if (direct) directTags[key] = moved;
  else tags[key] = moved;

  return withRecordDirectTags(withRecordTags(search, tags), directTags);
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
  if (search.missing) parameters.set("missing", search.missing);
  const refresh = canonicalRefresh(search.refresh);
  if (refresh) parameters.set("refresh", refresh);
  const since = validRFC3339Instant(search.since);
  if (since) parameters.set("since", since);
  const registered = since ? undefined : canonicalTimeWindow(search.registered, registeredPresets);
  if (registered) parameters.set("registered", registered);
  const refreshed = canonicalTimeWindow(search.refreshed, refreshedPresets);
  if (refreshed) parameters.set("refreshed", refreshed);
  const modified = canonicalTimeWindow(search.modified, modifiedPresets);
  if (modified) parameters.set("modified", modified);
  const size = canonicalSize(search.size);
  if (size) parameters.set("size", size);
  if (search.sort && search.sort !== "path") parameters.set("sort", search.sort);
  for (const [name, value] of Object.entries(search).sort(([left], [right]) => left.localeCompare(right))) {
    if ((name.startsWith("t.") || name.startsWith("dt.")) && value) parameters.set(name, String(value));
    if (name.startsWith("o.") && value !== undefined) parameters.set(name, routerSafeValue(String(value)));
  }
  if (search.storage) parameters.set("storage", search.storage);
  if (search.machine) parameters.set("machine", search.machine);
  if (search.path && recordStorageIDs(search)?.length === 1) parameters.set("path", search.path);
  if (search.q) parameters.set("q", search.q);
  if (search.inventory) parameters.set("inventory", search.inventory);
  if (search.measure) parameters.set("measure", search.measure);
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

/** registeredPresets are the relative registration windows, newest first. */
export const registeredPresets = ["24h", "7d", "30d"] as const;

/** refreshedPresets are the relative last-refresh windows: recent ones, then stale ones. */
export const refreshedPresets = ["within-24h", "within-7d", "older-7d", "older-30d", "older-90d"] as const;

/** modifiedPresets are the relative newest-modification windows: recent ones, then stale ones. */
export const modifiedPresets = ["within-7d", "within-30d", "older-30d", "older-90d", "older-180d", "older-365d"] as const;

/** TimeWindow is a parsed time-window URL value: a preset, or a range with at least one inclusive local date. */
export type TimeWindow<Preset extends string = string> = { kind: "preset"; preset: Preset } | { kind: "range"; from?: string; to?: string };

/** parseTimeWindow reads one of `presets`, or `from..to` with inclusive local dates. */
export function parseTimeWindow<Preset extends string>(value: unknown, presets: readonly Preset[]): TimeWindow<Preset> | undefined {
  if (typeof value !== "string") return undefined;
  if ((presets as readonly string[]).includes(value)) return { kind: "preset", preset: value as Preset };

  const match = /^(\d{4}-\d{2}-\d{2})?\.\.(\d{4}-\d{2}-\d{2})?$/.exec(value);
  if (!match) return undefined;

  const [, from, to] = match;
  if (!from && !to) return undefined;
  if ((from && !validCalendarDate(from)) || (to && !validCalendarDate(to))) return undefined;
  if (from && to && from > to) return undefined;

  return { kind: "range", from, to };
}

/** timeWindowValue encodes a window for the URL; an empty range encodes as no filter. */
export function timeWindowValue(chosen: TimeWindow): string | undefined {
  if (chosen.kind === "preset") return chosen.preset;
  if (!chosen.from && !chosen.to) return undefined;
  return `${chosen.from ?? ""}..${chosen.to ?? ""}`;
}

function canonicalTimeWindow(value: unknown, presets: readonly string[]): string | undefined {
  const parsed = parseTimeWindow(value, presets);
  return parsed ? timeWindowValue(parsed) : undefined;
}

/** SizeRange is a parsed `size` URL value: an inclusive lower and exclusive upper byte bound, at least one set. */
export type SizeRange = { gte?: number; lt?: number };

/** parseSizeRange reads `gte..lt` in whole bytes, either side optional. */
export function parseSizeRange(value: unknown): SizeRange | undefined {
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

/** sizeRangeValue encodes a size range for the URL; an unbounded range encodes as no filter. */
export function sizeRangeValue(range: SizeRange): string | undefined {
  if (range.gte === undefined && range.lt === undefined) return undefined;
  return `${range.gte ?? ""}..${range.lt ?? ""}`;
}

function canonicalSize(value: unknown): string | undefined {
  const parsed = parseSizeRange(value);
  return parsed ? sizeRangeValue(parsed) : undefined;
}

function validCalendarDate(value: string): boolean {
  const [year, month, day] = value.split("-").map(Number);
  if (month < 1 || month > 12) return false;
  return day >= 1 && day <= new Date(Date.UTC(year, month, 0)).getUTCDate();
}

function validRFC3339Instant(value: unknown): string | undefined {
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
