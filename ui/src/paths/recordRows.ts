import { byKey, isReservedKey } from "../record/keyOrder";

/**
 * One rule lays out a path's tags and its attributes, in a list's card and on the path's page.
 * A key's prefix is the part before its first dot. A section of FLAT_ROWS or fewer is one flat
 * list of whole keys. A longer one gives each prefix one heading, shown once, and its rows show
 * the key without the prefix; the keys with no prefix come first, under no heading. Groups go by
 * `error` first, then the order in which the storage's chosen keys name their prefixes, then A to
 * Z, and what records where a value came from (`derived`, `description`) last. Inside a group the
 * chosen keys come first, in that order, then A to Z. The order never depends on how many keys a
 * group has, so it does not move between sibling paths.
 */

/** FLAT_ROWS is the most rows a section shows as one flat list: whole keys, no headings. */
export const FLAT_ROWS = 8;

/** FOLD_ABOVE is the most rows a page shows of a section whole; a longer one shows its first FOLD_SHOWS. */
const FOLD_ABOVE = 12;

/** FOLD_SHOWS is how many rows a folded section shows. */
const FOLD_SHOWS = 10;

/** PROVENANCE are the prefixes whose keys say where a value came from; their groups close a section. */
const PROVENANCE = new Set(["derived", "description"]);

/**
 * keyPrefix is a key up to its first dot, or nothing for a key with no dot or whose first dot
 * starts or ends it (`.hidden`, `run.`): such a key shows whole, with the keys with no dot.
 */
export function keyPrefix(key: string) {
  const dot = key.indexOf(".");
  return dot <= 0 || dot === key.length - 1 ? undefined : key.slice(0, dot);
}

/** shortKey is a key as its group shows it: without its prefix and the dot after it, or whole where it has no prefix. */
export function shortKey(key: string) {
  const prefix = keyPrefix(key);
  return prefix === undefined ? key : key.slice(prefix.length + 1);
}

/** RecordGroup is one prefix's rows, or, with no prefix, the keys that have none. */
type RecordGroup<Row> = { prefix?: string; rows: Row[] };

/**
 * RecordLayout is one section of a path's record in reading order. `flat` says it shows as one
 * list of whole keys; otherwise each group with a prefix shows under it.
 */
export type RecordLayout<Row> = { flat: boolean; groups: RecordGroup<Row>[]; total: number };

/**
 * recordLayout orders one section of a path's record, its tags or its attributes, by the rule
 * above. `chosen` is the storage's chosen keys in the owner's order: `ui.header-attributes` for
 * attributes, `ui.featured-tags` for tags. The UI's own `ui.` keys are dropped.
 */
export function recordLayout<Row extends { key: string }>(entries: Row[], chosen: string[]): RecordLayout<Row> {
  const keyRank = new Map<string, number>();
  const prefixRank = new Map<string, number>();
  for (const key of chosen) {
    if (!keyRank.has(key)) keyRank.set(key, keyRank.size);
    const prefix = keyPrefix(key);
    if (prefix !== undefined && !prefixRank.has(prefix)) prefixRank.set(prefix, prefixRank.size);
  }

  const byPrefix = new Map<string | undefined, Row[]>();
  for (const entry of entries) {
    if (isReservedKey(entry.key)) continue;
    const prefix = keyPrefix(entry.key);
    byPrefix.set(prefix, [...byPrefix.get(prefix) ?? [], entry]);
  }

  const rank = (key: string) => keyRank.get(key) ?? keyRank.size;
  // Keys with no dot, then what went wrong, then the chosen prefixes, then the rest, then provenance.
  const place = (prefix?: string) => prefix === undefined ? 0 : prefix === "error" ? 1 : PROVENANCE.has(prefix) ? 4 : prefixRank.has(prefix) ? 2 : 3;
  const groups = [...byPrefix]
    .map(([prefix, rows]) => ({ prefix, rows: rows.sort((left, right) => rank(left.key) - rank(right.key) || byKey(left.key, right.key)) }))
    .sort((left, right) => place(left.prefix) - place(right.prefix)
      || (place(left.prefix) === 2 ? prefixRank.get(left.prefix!)! - prefixRank.get(right.prefix!)! : 0)
      || byKey(left.prefix ?? "", right.prefix ?? ""));
  const total = groups.reduce((sum, group) => sum + group.rows.length, 0);
  return { flat: total <= FLAT_ROWS, groups, total };
}

/** orderedKeys is keys in the order recordLayout shows them, the UI's own `ui.` keys dropped. */
export function orderedKeys(keys: string[], chosen: string[]): string[] {
  return recordLayout(keys.map((key) => ({ key })), chosen).groups.flatMap((group) => group.rows.map((row) => row.key));
}

/** TagBlock is the tags of one source: the path's own (`source` null), or those it inherits from one path. */
type TagBlock<Row> = { source: string | null; groups: RecordGroup<Row>[] };

/**
 * tagLayout orders a path's tags: its own first, then those of each path it inherits from, the
 * nearest first, each block by recordLayout. Whether the section is flat goes by all its tags.
 */
export function tagLayout<Row extends { key: string; source: string | null }>(entries: Row[], featured: string[]) {
  const sources = [...new Set(entries.map((entry) => entry.source))]
    .sort((left, right) => Number(left !== null) - Number(right !== null) || (right?.length ?? 0) - (left?.length ?? 0) || byKey(left ?? "", right ?? ""));
  const blocks: TagBlock<Row>[] = sources.map((source) => ({ source, groups: recordLayout(entries.filter((entry) => entry.source === source), featured).groups }))
    .filter((block) => block.groups.length > 0);
  const total = blocks.reduce((sum, block) => sum + block.groups.reduce((count, group) => count + group.rows.length, 0), 0);
  return { blocks, flat: total <= FLAT_ROWS, total };
}

/**
 * Fold is what a page shows of a long section: its groups cut to their first FOLD_SHOWS rows, how
 * many rows the cut hides, and the prefixes of those rows, in order, or none where it hides a key
 * with no prefix.
 */
type Fold<Row> = { groups: RecordGroup<Row>[]; hidden: number; prefixes: string[] };

/** foldLayout cuts a section of more than FOLD_ABOVE rows to its first FOLD_SHOWS, in reading order. */
export function foldLayout<Row extends { key: string }>(layout: RecordLayout<Row>): Fold<Row> {
  if (layout.total <= FOLD_ABOVE) return { groups: layout.groups, hidden: 0, prefixes: [] };

  let room = FOLD_SHOWS;
  const groups: RecordGroup<Row>[] = [];
  const prefixes: string[] = [];
  let named = true;
  for (const group of layout.groups) {
    if (room > 0) groups.push({ ...group, rows: group.rows.slice(0, room) });
    if (group.rows.length > room) {
      if (group.prefix === undefined) named = false;
      else prefixes.push(group.prefix);
    }
    room = Math.max(0, room - group.rows.length);
  }
  return { groups, hidden: layout.total - FOLD_SHOWS, prefixes: named ? prefixes : [] };
}

/**
 * bylineKeys are the `description.` attributes a path's description sums up in its byline:
 * `description.source` first, then the rest by key. They stay rows of the attributes too.
 */
export function bylineKeys(attributes: Record<string, unknown>): string[] {
  return Object.keys(attributes).filter((key) => keyPrefix(key) === "description")
    .sort((left, right) => Number(left !== "description.source") - Number(right !== "description.source") || byKey(left, right));
}

/**
 * LONG_VALUE is the longest value that shares a line with its key, and LONG_KEY the longest key,
 * as its row shows it, that keeps the key column: in a card, and in a page's narrower column.
 */
const LONG_VALUE = { card: 48, page: 24 };
const LONG_KEY = { card: 28, page: 21 };

/**
 * isLong says whether a row's value takes its own line under its key: a value longer than
 * LONG_VALUE or with a line break, or a key (`label`, as the row shows it) longer than LONG_KEY,
 * which is never cut. Each such row stacks alone, in its group's order (see PathRecord).
 */
export function isLong(text: string, label: string, layout: "card" | "page") {
  return text.length > LONG_VALUE[layout] || text.includes("\n") || label.length > LONG_KEY[layout];
}

/** CATEGORY_LENGTH is the longest value read as a category; a longer one, a command or a message say, is text to read and copy. */
const CATEGORY_LENGTH = 48;

/**
 * isCategorical says an attribute's value is a category, a word or a short phrase that other paths
 * may share, so a click on it filters by it as a tag's value does. A number, a boolean, a date or
 * time, an ISO 8601 duration and a long or multi-line value are figures or text to read.
 */
export function isCategorical(value: unknown): value is string {
  if (typeof value !== "string" || value.trim() === "" || value.length > CATEGORY_LENGTH || value.includes("\n")) return false;
  return !/^[-+]?[\d.,]+$/.test(value) && !/^\d{4}-\d{2}-\d{2}/.test(value) && !/^P(?=\d|T\d)[\dYMWDTHS.,]+$/.test(value);
}
