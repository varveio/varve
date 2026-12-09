import { headerFacts } from "../attributes/format";
import type { Tags } from "../explorer/legacyRows";
import { byKey, isReservedKey } from "../record/keyOrder";

/** LEAD_ROWS is how many rows lead a section of a path's record, and all a folded one shows. */
const LEAD_ROWS = 6;

/** FLAT_ROWS is the most rows a section shows as one flat list: no group headings, nothing folded. */
export const FLAT_ROWS = 8;

/** RecordGroup is a namespace's rows, shown under one heading by their leaves. */
type RecordGroup<Row> = { namespace: string; rows: Row[] };

/**
 * RecordRows are one section of a path's record in reading order: the lead rows, then the loose
 * rows (no dot, or alone in their namespace), then each namespace's group. Lead and loose rows show
 * their whole key; a group's rows show their leaf.
 */
export type RecordRows<Row> = { lead: Row[]; loose: Row[]; groups: RecordGroup<Row>[]; total: number };

/** namespace is a key up to its first dot, or nothing for a key with no dot. */
export function namespace(key: string) {
  const dot = key.indexOf(".");
  return dot < 0 ? undefined : key.slice(0, dot);
}

/**
 * recordRows orders one section of a path's record, its tags or its attributes. The UI's own
 * `ui.` keys are dropped. The keys of `lead` the path carries lead, in that order. A section of
 * FLAT_ROWS or fewer is one flat list, the rest by key; a longer one groups the rest by namespace,
 * one heading for a namespace with two or more of them, the others loose ahead of the groups.
 * Groups and rows go by key bytes, and no key shows twice.
 */
export function recordRows<Row extends { key: string }>(entries: Row[], lead: string[]): RecordRows<Row> {
  const shown = entries.filter((entry) => !isReservedKey(entry.key));
  const byName = new Map(shown.map((entry) => [entry.key, entry]));
  const leadRows = [...new Set(lead)].flatMap((key) => byName.get(key) ?? []);
  const rest = shown.filter((entry) => !leadRows.includes(entry)).sort((left, right) => byKey(left.key, right.key));
  if (shown.length <= FLAT_ROWS) return { lead: leadRows, loose: rest, groups: [], total: shown.length };

  const spaces = new Map<string, Row[]>();
  for (const entry of rest) {
    const space = namespace(entry.key);
    if (space !== undefined) spaces.set(space, [...spaces.get(space) ?? [], entry]);
  }
  const groups = [...spaces].filter(([, rows]) => rows.length > 1).map(([space, rows]) => ({ namespace: space, rows })).sort((left, right) => byKey(left.namespace, right.namespace));
  const grouped = new Set(groups.flatMap((group) => group.rows));
  return { lead: leadRows, loose: rest.filter((entry) => !grouped.has(entry)), groups, total: shown.length };
}

/**
 * tagLead is the keys that lead a path's tags: the storage's featured keys the path carries, in the
 * owner's order, topped up with its other tags, those set here before inherited ones, each by key;
 * LEAD_ROWS at most.
 */
export function tagLead(featured: string[], tags: Tags): string[] {
  const keys = Object.keys(tags).filter((key) => !isReservedKey(key));
  const lead = [...new Set(featured)].filter((key) => keys.includes(key));
  const others = keys.filter((key) => !lead.includes(key))
    .sort((left, right) => Number(tags[left].inherited_from !== null) - Number(tags[right].inherited_from !== null) || byKey(left, right));
  return [...lead, ...others].slice(0, LEAD_ROWS);
}

/**
 * attributeLead is the keys that lead a path's attributes: the storage's `ui.header-attributes`
 * the path carries, in that order, or without the setting the status, durations, hours, sizes and
 * places among them; topped up by what went wrong, then by key, with what records where a value
 * came from last; LEAD_ROWS at most.
 */
export function attributeLead(setting: string[] | undefined, attributes: Record<string, unknown>): string[] {
  const lead = headerFacts(attributes, setting, LEAD_ROWS);
  const others = Object.keys(attributes).filter((key) => !isReservedKey(key) && !lead.includes(key))
    .sort((left, right) => topUpRank(left) - topUpRank(right) || byKey(left, right));
  return [...lead, ...others].slice(0, LEAD_ROWS);
}

/**
 * topUpRank orders the attributes that top up a lead: an error (the `error` namespace, or a leaf
 * `error`, `message` or `failure`) first, provenance (`*.source`, `*.id`, `derived.*`) last.
 */
function topUpRank(key: string) {
  if (namespace(key) === "error" || /(?:^|\.)(?:error|message|failure)$/.test(key)) return 0;
  if (namespace(key) === "derived" || /\.(?:source|id)$/.test(key)) return 2;
  return 1;
}

/**
 * LONG_VALUE is the longest value that shares a line with its key, and LONG_KEY the longest key,
 * as its row shows it, that keeps the key column: in a card, and in a page's narrower column.
 */
const LONG_VALUE = { card: 48, page: 24 };
const LONG_KEY = { card: 28, page: 21 };

/**
 * isLong says whether a row takes the long layout, its key on its own line and its value under
 * it: for a value longer than LONG_VALUE or with a line break, or a key (`label`, as the row shows
 * it) longer than LONG_KEY, which is never cut.
 */
export function isLong(text: string, label: string, layout: "card" | "page") {
  return text.length > LONG_VALUE[layout] || text.includes("\n") || label.length > LONG_KEY[layout];
}
