import { useQuery } from "@tanstack/react-query";
import { storageListQuery } from "../api/v1/storage";
import { resourceHref } from "../navigation";
import { formatBytes } from "../paths/metrics";
import { utcDate, utcTime } from "../paths/RelativeTime";
import { isReservedKey } from "../record/keyOrder";
import { keyLeaf, keySuffix, numberText } from "../record/fields";
import { sizeBytes, sizeText } from "../record/query";

/**
 * Attributes are shown by one rule everywhere: list cells, totals, the header facts and Details.
 * The key's suffix is read first (`duration-s` is a duration), then the value's shape (an RFC 3339
 * string is a time). It is a naming convention, not a schema: a key that follows none shows its
 * value as it is. Values are untrusted, so only `http` and `https` URLs become external links;
 * a storage URL or a path becomes an internal link only where the page's resolver places it.
 */

type Unit = "bytes" | "seconds" | "milliseconds" | "hours" | "percent" | "usd" | "count" | "place";

const COUNT_WORDS = new Set(["count", "rows", "samples", "runs", "tasks", "files", "objects", "reads", "records", "items", "retries", "attempts", "steps"]);

/** keyUnit is what a key's suffix says its numbers are; a plural noun leading the leaf (`tasks-failed`) is a count. */
function keyUnit(key: string): Unit | undefined {
  switch (keySuffix(key)) {
    case "bytes": return "bytes";
    case "s": return "seconds";
    case "ms": return "milliseconds";
    case "hours": case "h": return "hours";
    case "pct": return "percent";
    case "usd": return "usd";
    case "dir": case "folder": case "path": case "file": return "place";
  }
  return COUNT_WORDS.has(keySuffix(key)) || COUNT_WORDS.has(keyLeaf(key).split("-")[0]) ? "count" : undefined;
}

/** TotalOp is how a column of one key's numbers is totaled. */
export type TotalOp = "sum" | "avg" | "max" | "min";

/** TOTAL_OP_WORDS names each operation, in the order the Measure menu offers them. */
export const TOTAL_OP_WORDS: Record<TotalOp, string> = { sum: "Sum", avg: "Average", max: "Greatest", min: "Least" };

/**
 * naturalOp is how a key's numbers total: the greatest for a peak or a maximum and the least for
 * a minimum, whatever their unit, as peaks never add; a sum for sizes, durations, hours, money and
 * counts; an average for percentages and ratios; none for other keys.
 */
export function naturalOp(key: string): TotalOp | undefined {
  const words = keyLeaf(key).split("-");
  if (words.some((word) => word === "peak" || word === "max" || word === "maximum" || word === "highest")) return "max";
  if (words.some((word) => word === "min" || word === "minimum" || word === "lowest")) return "min";
  const unit = keyUnit(key);
  if (unit === "percent" || /(?:^|-)(?:ratio|rate|accuracy|score|fraction)$/.test(keyLeaf(key))) return "avg";
  return unit && unit !== "place" ? "sum" : undefined;
}

/** formatDuration shows seconds as `412 ms`, `42 s`, `12m 5s`, `3h 8m` or `2d 4h`. */
export function formatDuration(seconds: number): string {
  if (seconds < 0) return `-${formatDuration(-seconds)}`;
  if (seconds < 1) return `${Math.round(seconds * 1000)} ms`;
  if (seconds < 60) return `${Number(seconds.toFixed(1))} s`;

  const whole = Math.round(seconds);
  const [days, hours, minutes, rest] = [Math.floor(whole / 86400), Math.floor(whole / 3600) % 24, Math.floor(whole / 60) % 60, whole % 60];
  const pair = (big: number, bigUnit: string, small: number, smallUnit: string) => small ? `${big}${bigUnit} ${small}${smallUnit}` : `${big}${bigUnit}`;
  if (days) return pair(days, "d", hours, "h");
  if (hours) return pair(hours, "h", minutes, "m");
  return pair(minutes, "m", rest, "s");
}

/** DURATION_UNITS are the seconds in each unit a typed duration may use. */
const DURATION_UNITS: Record<string, number> = { ms: 0.001, s: 1, m: 60, h: 3600, d: 86400, w: 604800 };

/** parseDuration reads `90s`, `30m`, `2h`, `1h30m` or `1d 4h` as seconds, or nothing. */
export function parseDuration(text: string): number | undefined {
  const parts = text.trim().toLowerCase().match(/\d+(?:\.\d+)?\s*(?:ms|[smhdw])/g);
  if (!parts || parts.join("").replace(/\s/g, "") !== text.trim().toLowerCase().replace(/\s/g, "")) return undefined;
  return parts.reduce((total, part) => {
    const [, amount, unit] = /^(\d+(?:\.\d+)?)\s*(ms|[smhdw])$/.exec(part)!;
    return total + Number(amount) * DURATION_UNITS[unit];
  }, 0);
}

/** durationInput writes seconds as a typed duration, such as `2h` or `1h30m`, or a plain number when not whole. */
function durationInput(seconds: number) {
  if (!Number.isInteger(seconds) || seconds <= 0) return String(seconds);
  const parts: string[] = [];
  let rest = seconds;
  for (const unit of ["d", "h", "m", "s"]) {
    const size = DURATION_UNITS[unit];
    if (rest >= size) {
      parts.push(`${Math.floor(rest / size)}${unit}`);
      rest %= size;
    }
  }
  return parts.join("");
}

/** BoundInput reads what is typed for one end of a key's range: the number to compare, the text to compare as text, or a problem. */
export type BoundInput = { value: number | string } | { problem: string };

/**
 * parseAttributeBound reads a typed range end by the key's suffix: a size for `-bytes` (`10GiB`), a
 * duration for `-s`, `-ms` and `-hours` (`2h`, `90s`; a bare number is in the key's own unit), else
 * a number. Text that is none of these is compared as text, as ISO dates are, unless the key holds
 * only numbers (`numbersOnly`).
 */
export function parseAttributeBound(key: string, text: string, numbersOnly: boolean): BoundInput {
  const trimmed = text.trim();
  const plain = numberText(trimmed);
  const unit = keyUnit(key);
  if (unit === "bytes") {
    const bytes = plain ?? sizeBytes(trimmed);
    return bytes === undefined ? { problem: "Use a size such as 500MiB or 10GiB" } : { value: bytes };
  }
  if (unit === "seconds" || unit === "milliseconds" || unit === "hours") {
    const seconds = parseDuration(trimmed);
    const perUnit = unit === "seconds" ? 1 : unit === "milliseconds" ? 0.001 : 3600;
    if (plain !== undefined) return { value: plain };
    return seconds === undefined ? { problem: "Use a duration such as 90s, 30m or 2h" } : { value: seconds / perUnit };
  }
  if (plain !== undefined) return { value: plain };
  return numbersOnly ? { problem: "Enter a number" } : { value: trimmed };
}

/** formatAttributeBound writes a range end back as it would be typed: `10GiB`, `2h`, or the number or text itself. */
export function formatAttributeBound(key: string, value: number | string): string {
  if (typeof value === "string") return value;
  const unit = keyUnit(key);
  if (unit === "bytes") return sizeText(value);
  if (unit === "seconds") return durationInput(value);
  if (unit === "milliseconds") return Number.isInteger(value / 1000) ? durationInput(value / 1000) : String(value);
  return String(value);
}

/** LinkResolver places values that name storage: a storage URL of a storage here, and a path of the page's storage. */
export type LinkResolver = {
  storageURL?(url: string): string | undefined;
  path?(value: string): string | undefined;
  /**
   * ownPath is the path inside the page's storage that a value placed there names, a storage URL
   * of that same storage or a path of it, as the storage spells it: a Filesystem folder without its
   * final slash. It is undefined for a storage URL of another storage.
   */
  ownPath?(value: string): string | undefined;
};

/**
 * FormattedValue is a value ready to show, its exact form in `title`, where it leads, and the
 * path in the page's own storage it leads to, if it does.
 */
export type FormattedValue = { text: string; title?: string; numeric: boolean; href?: string; external?: boolean; path?: string };

const grouped = (value: number, digits: number) => value.toLocaleString("en-US", { maximumFractionDigits: digits });

function numberValue(value: number, unit: Unit | undefined, named = false): FormattedValue {
  // Fifteen significant digits: a sum of stored figures shows none of the noise floating point adds.
  const exact = grouped(Number(value.toPrecision(15)), 20);
  const shown = (text: string, title = exact): FormattedValue => ({ text, title, numeric: true });
  switch (unit) {
    case "bytes": return shown(formatBytes(value), `${exact} bytes`);
    case "seconds": return shown(formatDuration(value), `${exact} s`);
    case "milliseconds": return shown(formatDuration(value / 1000), `${exact} ms`);
    // A key that spells its unit out, as `cpu-hours` does, is read beside its value everywhere, so the value does not say it again.
    case "hours": return shown(named ? grouped(value, 1) : `${grouped(value, 1)} h`, `${exact} h`);
    case "percent": return shown(`${grouped(value, 1)} %`, `${exact} %`);
    case "usd": return shown(value.toLocaleString("en-US", { currency: "USD", style: "currency" }), `${exact} USD`);
  }
  return shown(value !== 0 && Math.abs(value) < 1 ? value.toLocaleString("en-US", { maximumSignificantDigits: 3 }) : grouped(value, 2));
}

/** webLink reads an `http` or `https` URL as an external link, and anything else as nothing. */
function webLink(value: string) {
  try {
    const url = new URL(value);
    return url.protocol === "http:" || url.protocol === "https:" ? url : undefined;
  } catch {
    return undefined;
  }
}

/** middle shortens text to at most `limit` characters, keeping both ends. */
export function middle(text: string, limit = 56) {
  return text.length <= limit ? text : `${text.slice(0, limit / 2)}…${text.slice(text.length - limit / 2 + 1)}`;
}

/**
 * formatAttribute shows one attribute value by its key's suffix, then its shape: a size, a
 * duration, hours, a percentage or money; a time; a web link; a storage URL or a path the
 * resolver places; or the value as it is. Null or absent is "—", never 0. A storage URL names an
 * object, or a prefix where it ends in `/` or its key names a folder (`-dir`, `-folder`). A value
 * with any other scheme names no place, under any key.
 */
export function formatAttribute(key: string, value: unknown, resolver?: LinkResolver): FormattedValue {
  if (value === null || value === undefined) return { text: "—", numeric: false };
  if (typeof value === "boolean") return { text: value ? "yes" : "no", numeric: false };
  if (typeof value === "number") return numberValue(value, keyUnit(key), keySuffix(key) === "hours");
  const text = typeof value === "string" ? value : JSON.stringify(value) ?? "";

  if (/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:\d{2})$/.test(text) && utcTime(text)) return { text: utcTime(text)!, title: text, numeric: false };
  // A time or a day its source gave no zone reads in the same style, and says no zone: the record asserts none.
  const local = /^(\d{4}-\d{2}-\d{2})(?:T(\d{2}:\d{2})(?::\d{2}(?:\.\d+)?)?)?$/.exec(text);
  const day = local && utcDate(`${local[1]}T00:00:00Z`);
  if (local && day) return { text: local[2] ? `${day}, ${local[2]}` : day, title: local[2] ? `${text}, with no time zone recorded` : text, numeric: false };
  const web = webLink(text);
  if (web) return { text: middle(`${web.host}${web.pathname === "/" ? "" : web.pathname}${web.search}`), title: text, numeric: false, href: web.href, external: true };
  const url = /^(?:s3|gs|az):\/\/[^/\s]+/.test(text) ? (/^(?:dir|folder)$/.test(keySuffix(key)) && !text.endsWith("/") ? `${text}/` : text) : undefined;
  const internal = url ? resolver?.storageURL?.(url)
    : keyUnit(key) === "place" && text !== "" && !/\s|^\/|^[a-z][a-z\d+.-]*:\/\/|(?:^|\/)\.\.?(?:\/|$)/i.test(text) ? resolver?.path?.(text) : undefined;
  // A place here is shown as its path in that storage, shortened in the middle; the title keeps it whole.
  if (internal) return { text: middle(text.replace(/^\w+:\/\/[^/]+\//, "")), title: text, numeric: false, href: internal, path: resolver?.ownPath?.(url ?? text) };
  return { text, title: text.length > 80 ? text : undefined, numeric: false };
}

/**
 * useLinkResolver places storage URLs whose bucket or container is a storage of this record, and
 * paths of the storage `here`, the page's own.
 */
export function useLinkResolver(here?: string): LinkResolver {
  const storage = useQuery(storageListQuery);
  const own = here === undefined ? undefined : storage.data?.find((item) => item.id === here);
  /** placed is the storage of this record a storage URL names, and the key or key prefix in it. */
  const placed = (url: string) => {
    const match = /^(s3|gs|az):\/\/([^/]+)\/?(.*)$/.exec(url);
    const protocol = match && { s3: "s3", gs: "gcs", az: "azure" }[match[1]];
    const found = match && storage.data?.find((item) => item.kind === "bucket" && item.protocol === protocol
      && [(item.settings as { bucket?: string }).bucket, (item.settings as { container?: string }).container].includes(match[2]));
    if (!found || !match) return undefined;
    return { found, rest: match[3] };
  };
  return {
    storageURL(url) {
      const place = placed(url);
      return place && resourceHref("bucket", place.found.slug ?? place.found.id, place.rest);
    },
    ownPath(value) {
      if (!/^(?:s3|gs|az):\/\//.test(value)) return own && (own.kind === "filesystem" ? value.replace(/\/+$/, "") : value);
      const place = placed(value);
      return place && place.found.id === here ? place.rest : undefined;
    },
    path: own ? (value) => resourceHref(own.kind, own.slug ?? own.id, value) : undefined,
  };
}

/** factLabel names an attribute in a column heading or a sort: its leaf without a unit suffix the value already shows. */
export function factLabel(key: string) {
  return keyLeaf(key).replace(/-(?:s|ms|bytes)$/, "");
}

/**
 * headerFacts chooses up to `limit` attributes to lead a path's facts: the first of `chosen`, the
 * storage's `ui.header-attributes`, that the path carries; without that list, its status-like
 * keys, then durations, hours, sizes, and places, each short enough for one line.
 */
export function headerFacts(attributes: Record<string, unknown>, chosen: string[] | undefined, limit: number): string[] {
  const keys = Object.keys(attributes).filter((key) => !isReservedKey(key));
  if (chosen) return chosen.filter((key) => keys.includes(key)).slice(0, limit);

  const rank = (key: string) => {
    const unit = keyUnit(key);
    if (/(?:^|-)(?:status|outcome|state|exit-code)$/.test(keyLeaf(key))) return 0;
    if (unit === "seconds" || unit === "milliseconds") return 1;
    if (unit === "hours") return 2;
    if (unit === "bytes") return 3;
    if (unit === "place" || /^(?:s3|gs|az):\/\//.test(String(attributes[key]))) return 4;
    return undefined;
  };
  return keys
    .filter((key) => rank(key) !== undefined && String(attributes[key]).length <= 160)
    .sort((left, right) => rank(left)! - rank(right)! || left.localeCompare(right))
    .slice(0, limit);
}

/** headerSetting reads the storage root's `ui.header-attributes`, a JSON array of keys, or nothing. */
export function headerSetting(rootAttributes: Record<string, unknown> | null | undefined): string[] | undefined {
  return keyListSetting(rootAttributes, "ui.header-attributes");
}

/** keyListSetting reads a storage root's attribute that holds a JSON array of keys, or nothing. */
export function keyListSetting(attributes: Record<string, unknown> | null | undefined, name: string): string[] | undefined {
  const value = attributes?.[name];
  try {
    const keys: unknown = typeof value === "string" ? JSON.parse(value) : undefined;
    return Array.isArray(keys) ? keys.filter((key): key is string => typeof key === "string") : undefined;
  } catch {
    return undefined;
  }
}
