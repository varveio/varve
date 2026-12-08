
/**
 * Fields name the keys a registered path can be listed, sorted and filtered by: a tag key, read
 * as its effective value, or an attribute key, read on the path itself. The URL spells a column
 * `t:KEY` or `a:KEY` in `cols` and an attribute order `a:KEY:desc` in `sort`. `:` is outside the
 * key grammar, so a token never collides with a key. Conditions on keys are terms of the query
 * (`query.ts`).
 */

/** Field is a tag or attribute key, as a column names it. */
export type Field = { kind: "tag" | "attribute"; key: string };

/** KEY is the API's `Key` grammar, unanchored, for the patterns that read a key; a key is also at most 128 characters. */
export const KEY = "[a-z0-9][a-z0-9._-]*";

const KEY_ONLY = new RegExp(`^${KEY}$`);

/** validKey says whether text is in the API's `Key` grammar. */
export function validKey(key: unknown): key is string {
  return typeof key === "string" && key.length <= 128 && KEY_ONLY.test(key);
}

/** fieldToken spells a field for the URL. */
function fieldToken(field: Field) {
  return `${field.kind === "tag" ? "t" : "a"}:${field.key}`;
}

/** parseColumns reads `cols`: its key columns in order, each once; anything else is left out. */
export function parseColumns(value: string | undefined): Field[] {
  const columns: Field[] = [];
  for (const token of value?.split(",") ?? []) {
    const match = /^([ta]):(.*)$/.exec(token.trim());
    if (!match || !validKey(match[2])) continue;
    const field: Field = { kind: match[1] === "t" ? "tag" : "attribute", key: match[2] };
    if (!columns.some((column) => fieldToken(column) === fieldToken(field))) columns.push(field);
  }
  return columns;
}

/** columnsValue spells key columns for `cols`, or nothing for none. */
export function columnsValue(columns: Field[]) {
  return columns.length ? columns.map(fieldToken).join(",") : undefined;
}

/** numberText reads text as a finite number, or nothing: `137`, `-1.5`, `1e3`, never `""`. */
export function numberText(text: string) {
  const number = /^-?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/.test(text) ? Number(text) : undefined;
  return number !== undefined && Number.isFinite(number) ? number : undefined;
}

/** keyLeaf is a key's last `.` segment: `nextflow.duration-s` → `duration-s`. */
export function keyLeaf(key: string) {
  return key.slice(key.lastIndexOf(".") + 1);
}

/** keySuffix is the last `-` segment of a key's leaf, or the whole leaf: `duration-s` → `s`. */
export function keySuffix(key: string) {
  const leaf = keyLeaf(key);
  return leaf.slice(leaf.lastIndexOf("-") + 1);
}
