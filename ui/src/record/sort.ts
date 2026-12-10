import { keySuffix, validKey } from "./fields";
import { BUILTINS } from "./query";

/**
 * Sort is a list's order: a field as the query names it, and a direction. The field is a built-in
 * word (`size`), a tag key (`my-core.pipeline`, or `"size"` in quotes where the key is a word the
 * URL reads otherwise), or an attribute key after `@`. The URL spells it `sort=size` and
 * `sort=-size`; the path ascending is no `sort` at all. The address keeps that spelling, which the
 * router writes back as it is, and each list reads it with parseSort.
 */
export type Sort = { field: string; dir: "asc" | "desc" };

/** SORT_FIELDS are the built-in fields a list of registered paths sorts by. */
const SORT_FIELDS = ["path", "size", "files", "modified", "registered", "refreshed"] as const;

/** PATH_SORT is the order a list has when the URL names none. */
export const PATH_SORT: Sort = { field: "path", dir: "asc" };

/** sortTagField is how a sort names a tag key: in quotes when the bare key would read as a word. */
export function sortTagField(key: string) {
  return BUILTINS.includes(key) ? `"${key}"` : key;
}

/** parseSort reads the URL's `sort`: `size`, `-size`, `-@task.peak-rss-bytes`, `my-core.pipeline` or `-"size"`. */
export function parseSort(text: unknown): Sort | undefined {
  if (typeof text !== "string") return undefined;
  const dir = text.startsWith("-") ? "desc" : "asc";
  const field = /^-?(@?)(?:"(.*)"|(.*))$/.exec(text)!;
  const key = field[2] ?? field[3];
  if ((SORT_FIELDS as readonly string[]).includes(key) && !field[1] && field[2] === undefined) return { field: key, dir };
  if (!validKey(key)) return undefined;
  return { field: field[1] ? `@${key}` : sortTagField(key), dir };
}

/** sortParam spells a sort for the URL; the path ascending is none. */
export function sortParam(sort: Sort | undefined) {
  if (!sort || (sort.field === "path" && sort.dir === "asc")) return undefined;
  return `${sort.dir === "desc" ? "-" : ""}${sort.field}`;
}

/** sortOn says what a sort's field names. */
export function sortOn(field: string): "builtin" | "tag" | "attribute" {
  if (field.startsWith("@")) return "attribute";
  return (SORT_FIELDS as readonly string[]).includes(field) ? "builtin" : "tag";
}

/** sortKey is the key a tag or attribute field names, without `@` or quotes; a built-in word as it is. */
export function sortKey(field: string) {
  return field.replace(/^@/, "").replace(/^"(.*)"$/, "$1");
}

/** sameSort says whether two sorts are one order, an absent one being the path ascending. */
export function sameSort(left: Sort | undefined, right: Sort | undefined) {
  const [a, b] = [left ?? PATH_SORT, right ?? PATH_SORT];
  return a.field === b.field && a.dir === b.dir;
}

/** firstDirection is the direction a field is first sorted in: A to Z for the path and tags, largest or newest first for the rest. */
export function firstDirection(field: string): Sort["dir"] {
  return field === "path" || sortOn(field) === "tag" ? "asc" : "desc";
}

/**
 * nextSort is the order a press on a field's heading asks: its first direction, then the other,
 * then back to the path ascending. The path heading only turns around.
 */
export function nextSort(current: Sort | undefined, field: string): Sort {
  const now = current ?? PATH_SORT;
  if (now.field !== field) return { field, dir: firstDirection(field) };
  const other: Sort = { field, dir: now.dir === "asc" ? "desc" : "asc" };
  return field === "path" || now.dir === firstDirection(field) ? other : PATH_SORT;
}

/** SortKind is how a field's values read, and so how its directions are named. */
type SortKind = "text" | "number" | "time";

/** TIME_WORDS end the leaf of an attribute that holds a time, as `run.started` and `run.finished-at` do. */
const TIME_WORDS = new Set(["at", "on", "date", "started", "finished", "completed", "ended", "created", "updated"]);

function sortKind(field: string, numeric: boolean): SortKind {
  if (field === "size" || field === "files") return "number";
  if (field === "modified" || field === "registered" || field === "refreshed") return "time";
  // A time sorts as its text does, and its two directions are still the oldest and the newest first.
  if (sortOn(field) === "attribute" && TIME_WORDS.has(keySuffix(sortKey(field)))) return "time";
  return sortOn(field) === "attribute" && numeric ? "number" : "text";
}

const DIRECTION_WORDS: Record<SortKind, [string, string]> = {
  text: ["A to Z", "Z to A"],
  number: ["Smallest first", "Largest first"],
  time: ["Oldest first", "Newest first"],
};

/** directionWords names a field's two directions, ascending then descending; an attribute reads as numbers unless `numeric` is false. */
export function directionWords(field: string, numeric = true): [string, string] {
  return DIRECTION_WORDS[sortKind(field, numeric)];
}

/** directionWord names one direction of a field. */
export function directionWord(sort: Sort, numeric = true) {
  return directionWords(sort.field, numeric)[sort.dir === "asc" ? 0 : 1];
}
