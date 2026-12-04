import type { components } from "../api/v1.gen";

type Field = components["schemas"]["FilePatternSummaryField"];

/** Segment is one run of a template as shown: fixed text, or a numbered placeholder and its field. */
export type Segment = { text: string; placeholder?: number; field?: Field };

/**
 * templateSegments splits a row's template into its fixed text and its placeholders, which stay
 * numbered as the answer numbers them (`{1}`, `{2}`) so that they point at the rows of the Fields
 * table. A brace in a template is always a placeholder's (`FilePatternSummaryRow.template`).
 */
export function templateSegments(template: string, fields: Field[]): Segment[] {
  const segments: Segment[] = [];
  let at = 0;
  for (const match of template.matchAll(/\{(\d+)\}/g)) {
    if (match.index > at) segments.push({ text: template.slice(at, match.index) });
    const placeholder = Number(match[1]);
    segments.push({ text: match[0], placeholder, field: fields.find((field) => field.placeholder === placeholder) });
    at = match.index + match[0].length;
  }
  if (at < template.length) segments.push({ text: template.slice(at) });
  return segments;
}

/** middleShortened keeps a value of more than `limit` characters to its two ends around an ellipsis. */
export function middleShortened(value: string, limit = 20) {
  const chars = [...value];
  if (chars.length <= limit) return value;

  const keep = limit - 1;
  return `${chars.slice(0, Math.ceil(keep / 2)).join("")}…${chars.slice(chars.length - Math.floor(keep / 2)).join("")}`;
}
