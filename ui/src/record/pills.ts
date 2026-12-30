import { formatBytes } from "../paths/metrics";
import type { FilterStep } from "./FilterPicker";
import { plainTerm, presenceTerm, sizeBytes, termValues, type QueryToken } from "./query";

/** valuesLabel says a term's values for a pill: a value with a comma, a quote or spaces at its ends is quoted, so `succ,eeded` never reads as two values. */
export function valuesLabel(values: string[]) {
  return values.map((value) => /[,"]|^\s|\s$|^$/.test(value) ? JSON.stringify(value) : value).join(", ");
}

const comparisons: Record<string, string> = { ">": ">", ">=": "≥", "<": "<", "<=": "≤" };

/** SIZE_FIELDS are the fields whose values are sizes, which a pill writes as the page does. */
const SIZE_FIELDS = ["size", "file_size", "on_disk"];

/**
 * tokenParts says one item of the query as a pill's two parts, what it is about and its value:
 * `env:` · `prod, dev`, `not stage:` · `tmp`, `has` · `@error`, `size ≥` · `1.0 GiB`,
 * `owner (direct):` · `ana`. Free text is in quotes and a group is as typed, with no key part.
 */
export function tokenParts(text: string, token: QueryToken): { key: string; value: string } {
  if (token.kind === "group") return { key: "", value: text.slice(token.start, token.end) };
  if (token.kind === "word") return { key: "", value: JSON.stringify(token.text) };
  const { match } = token;
  const field = token.direct ? `${token.key} (direct)` : token.field;
  if (match === "*") return { key: token.negated ? "no" : "has", value: field };
  // A size in powers of 1000 is shown in its unit, `1 GB`, as 954 MiB would not read as what was typed.
  const shown = (value: string) => !SIZE_FIELDS.includes(field) || sizeBytes(value) === undefined ? value : /[KMGTPE]B$/i.test(value) ? value.replace(/ ?([KMGTPE]B)$/i, (_, unit: string) => ` ${unit.toUpperCase()}`) : formatBytes(sizeBytes(value)!);
  const not = token.negated ? "not " : "";
  const comparison = /^([<>]=?)(.+)$/.exec(match);
  if (comparison) return { key: `${not}${field} ${comparisons[comparison[1]]}`, value: shown(comparison[2]) };
  const values = termValues(match);
  const range = values ? undefined : /^([^"*\\]+?)\.\.([^"*\\]+)$/.exec(match);
  if (range) return { key: `${not}${field}`, value: `${shown(range[1])} – ${shown(range[2])}` };
  return { key: `${not}${field}:`, value: values ? valuesLabel(values) : match };
}

/** tokenLabel says one item of the query in a pill's words: its two parts as one line. */
export function tokenLabel(text: string, token: QueryToken) {
  const { key, value } = tokenParts(text, token);
  return key ? `${key} ${value}` : value;
}

/**
 * tokenStep is the picker step that edits a term, where one can show it: a tag's values or its
 * absence, a direct tag's values, an attribute's values, bounds or presence, a size or time window,
 * and refresh states. Anything else is edited in the bar.
 */
export function tokenStep(token: QueryToken): FilterStep | undefined {
  if (token.kind !== "term") return undefined;
  const { key, match, negated, on } = token;
  if (token.direct) return plainTerm(token) ? { kind: "tag", key, direct: true } : undefined;
  if (on === "builtin") return (key === "size" || key === "registered" || key === "refreshed" || key === "modified" || (key === "refresh" && plainTerm(token))) && !negated ? { kind: key } : undefined;
  if (on === "attribute") return plainTerm(token) || match === "*" || (!negated && /^(?:>=|<)[^=]/.test(match)) ? { kind: "attribute", key } : undefined;
  return plainTerm(token) || presenceTerm(token, true) ? { kind: "tag", key } : undefined;
}
