import { KEY } from "./fields";

/**
 * A query is a filter in Varve's search syntax, the text of the search bar, sent as
 * `PathFilter.query`: `env:prod @task.exit-code:137,143 -stage:tmp size:>1GiB sigma`. The server
 * reads it (api/v1/spec/api/schemas/PathFilter.md#query); the browser only finds where each item
 * of its top level starts and ends, which field a term names and the text of its match. Chips say
 * the items by these tokens, and the pickers, the fold of old URLs and the sent text rewrite items
 * in place by them, so their spans must agree with the golden table,
 * `api/v1/spec/api/filter-query.golden.json`.
 */

type Span = { start: number; end: number };

/** QueryToken is one top-level item: free text, a `FIELD:MATCH` term, or a group in parentheses or of `OR`. Offsets are UTF-16. */
export type QueryToken = WordToken | TermToken | GroupToken;

/** WordToken is free text; text is the word with its quotes and escapes read. */
export type WordToken = Span & { kind: "word"; text: string };

/** GroupToken is a group in parentheses, `-(…)` when negated, or a whole top level joined by `OR`. */
export type GroupToken = Span & { kind: "group"; negated?: boolean };

/** TermToken is a `FIELD:MATCH` term. */
export type TermToken = Span & {
  kind: "term";
  /** The field as written: `key`, `@key`, a built-in word, `"key"` with its quotes, or `direct:` and a key. */
  field: string;
  /** The key the field names, without `@`, quotes or `direct:`: a tag's or an attribute's key, or a built-in word. */
  key: string;
  /** What the field names: a tag's value, an attribute set on the path, or a built-in field. */
  on: "tag" | "attribute" | "builtin";
  /** Set for `direct:KEY`, the tag's value set on the path itself rather than its effective value. */
  direct?: boolean;
  negated?: boolean;
  /** The match, as written after `FIELD:`. */
  match: string;
};

/** QueryProblem is text that cannot be split into items: an unclosed quote or parenthesis. */
type QueryProblem = { start: number; end: number; message: string };

/**
 * BUILTINS are the reserved words of a query, the response's names for its figures and the two
 * fields spelled with a dash, which the server refuses with the word to write; a tag with one
 * of these keys is written `"key":`. The golden table's `words` are the server's list.
 */
export const BUILTINS = [
  "path", "size", "file_size", "on_disk", "files", "modified", "registered", "refreshed", "refresh", "direct", "cost", "is", "has",
  "shown_bytes", "size_bytes", "allocated_bytes", "file_count", "last_modified_at", "registered_at", "observed_at",
  "file-size", "on-disk",
];

// A quoted key is tried as such, so `direct:"size":` is not read as the key direct.
const TERM_HEAD = new RegExp(`^(?<minus>-?)(?<direct>direct:)?(?:"(?<quoted>${KEY})"|(?<at>@?)(?<key>${KEY})):`);
const SPACE = /[ \t\n\r]/;

type Lexeme = { kind: "item" | "open" | "close" | "or" | "and"; start: number; end: number; negated?: boolean };

// Each surrogate pair is one character after a \, as Go reads one rune.
function charLength(text: string, at: number) {
  return (text.codePointAt(at) ?? 0) > 0xffff ? 2 : 1;
}

/** lex splits text as the server does: spaces separate items, `(`, `-(` and `)` stand alone, and a quoted run or an escaped character stays in its item. */
function lex(text: string): Lexeme[] | QueryProblem {
  const lexemes: Lexeme[] = [];
  for (let at = 0; at < text.length;) {
    const character = text[at];
    if (SPACE.test(character)) at++;
    else if (character === "(" || character === ")") lexemes.push({ kind: character === "(" ? "open" : "close", start: at, end: ++at });
    else if (character === "-" && text[at + 1] === "(") lexemes.push({ kind: "open", start: at, end: at += 2, negated: true });
    else {
      const start = at;
      while (at < text.length && !SPACE.test(text[at]) && text[at] !== "(" && text[at] !== ")") {
        if (text[at] === "\\") {
          if (at + 1 === text.length) return { start: at, end: at + 1, message: "a \\ escapes the character after it, and none follows" };
          at += 1 + charLength(text, at + 1);
        } else if (text[at] === "\"") {
          const open = at;
          for (at++; at < text.length && text[at] !== "\""; at++) if (text[at] === "\\") at++;
          if (at >= text.length) return { start: open, end: text.length, message: "a quote is not closed" };
          at++;
        } else at++;
      }
      const raw = text.slice(start, at);
      lexemes.push({ kind: raw === "OR" ? "or" : raw === "AND" ? "and" : "item", start, end: at });
    }
  }
  return lexemes;
}

/** literal reads quotes and escapes: `"exit code"` is `exit code`, `a\*b` is `a*b`. */
function literal(raw: string) {
  let text = "";
  for (let at = 0; at < raw.length;) {
    if (raw[at] === "\\") {
      const length = charLength(raw, at + 1);
      text += raw.slice(at + 1, at + 1 + length);
      at += 1 + length;
    } else if (raw[at] === "\"") {
      for (at++; at < raw.length && raw[at] !== "\""; at++) {
        if (raw[at] === "\\") at++;
        text += raw[at] ?? "";
      }
      at++;
    } else text += raw[at++];
  }
  return text;
}

function item(text: string, { start, end }: Lexeme): QueryToken {
  const raw = text.slice(start, end);
  const head = TERM_HEAD.exec(raw);
  if (!head?.groups) return { kind: "word", start, end, text: literal(raw) };
  const { minus, direct, quoted, at, key } = head.groups;
  const on = at ? "attribute" : !quoted && !direct && BUILTINS.includes(key) ? "builtin" : "tag";
  const field = (direct ?? "") + (quoted ? `"${quoted}"` : at + key);
  return {
    kind: "term", start, end, field, key: quoted ?? key, on,
    ...(direct ? { direct: true } : {}), ...(minus ? { negated: true } : {}),
    match: raw.slice(head[0].length),
  };
}

/**
 * tokenizeQuery splits a query into its top-level items. A top level joined by `OR` is one group
 * from its first item to its last, and `or` is set; `AND` joins and is no item. Everything but an unclosed quote or
 * parenthesis is left for the server to judge.
 */
export function tokenizeQuery(text: string): { tokens: QueryToken[]; or?: true; problem?: QueryProblem } {
  const lexemes = lex(text);
  if (!Array.isArray(lexemes)) return { tokens: [], problem: lexemes };

  const tokens: QueryToken[] = [];
  const open: Lexeme[] = [];
  let or = false;
  for (const lexeme of lexemes) {
    if (lexeme.kind === "open") open.push(lexeme);
    else if (lexeme.kind === "close") {
      const from = open.pop();
      if (!from) return { tokens: [], problem: { start: lexeme.start, end: lexeme.end, message: "this ) closes no (" } };
      if (!open.length) tokens.push({ kind: "group", start: from.start, end: lexeme.end, ...(from.negated ? { negated: true } : {}) });
    } else if (open.length || lexeme.kind === "and") continue;
    else if (lexeme.kind === "or") or = true;
    else tokens.push(item(text, lexeme));
  }
  const unclosed = open.at(-1);
  if (unclosed) return { tokens: [], problem: { start: unclosed.start, end: unclosed.end, message: "this ( is not closed" } };
  if (or && tokens.length) return { tokens: [{ kind: "group", start: tokens[0].start, end: tokens.at(-1)!.end }], or: true };
  return { tokens };
}

/**
 * queryReady says whether a draft is worth asking about while it is typed: it splits into items
 * and no term is still waiting for its value, as `env:`, `env:prod,` and `size:>=` are.
 */
export function queryReady(text: string) {
  const { tokens, problem } = tokenizeQuery(text);
  return !problem && tokens.every((token) => token.kind !== "term" || !/(?:^|,|\.\.|^[<>]=?)$/.test(token.match));
}

/**
 * termValues reads a match that is values joined by commas, each taken to the letter, as a picker
 * writes it: undefined when it compares, is a range, or has a wildcard.
 */
export function termValues(match: string): string[] | undefined {
  if (/^[<>]/.test(match)) return undefined;
  const values: string[] = [];
  let start = 0;
  for (let at = 0; at <= match.length;) {
    const character = match[at];
    if (character === "\\") at += 1 + charLength(match, at + 1);
    else if (character === "\"") {
      for (at++; at < match.length && match[at] !== "\""; at++) if (match[at] === "\\") at++;
      at++;
    } else if (character === "*" || character === "." && match[at + 1] === ".") return undefined;
    else if (character === "," || at === match.length) {
      if (at === start) return undefined;
      values.push(literal(match.slice(start, at)));
      start = ++at;
    } else at++;
  }
  return values;
}

/**
 * quoteValue writes a value to be read to the letter: in quotes, with `"` and `\` escaped, when it
 * holds a space or a character the syntax reads (`,` `(` `)` `"` `*` `\` `..`), starts with `>` or
 * `<`, or is empty.
 */
export function quoteValue(value: string) {
  return /[\s,()"*\\]|\.\.|^[<>]|^$/.test(value) ? `"${value.replace(/["\\]/g, "\\$&")}"` : value;
}

/** tagField is how a query names a tag key: as itself, or in quotes when it is a built-in word. */
export function tagField(key: string) {
  return BUILTINS.includes(key) ? `"${key}"` : key;
}

/** valuesTerm is `FIELD:V1,V2`, each value quoted where it needs to be. */
export function valuesTerm(field: string, values: string[]) {
  return `${field}:${values.map(quoteValue).join(",")}`;
}

/**
 * sizeBytes reads a size term's value as the server does: a number and K, M, G, T (and KiB…) in
 * powers of 1024, KB… in powers of 1000, or bytes. A size that is not whole bytes is undefined.
 */
export function sizeBytes(text: string) {
  const match = /^([0-9]+(?:\.[0-9]+)?) ?(B|[KMGT]|[KMGT]iB|[KMGT]B)?$/.exec(text);
  if (!match) return undefined;
  const unit = match[2] && match[2] !== "B" ? (match[2].length === 2 ? 1000 : 1024) ** ("KMGT".indexOf(match[2][0]) + 1) : 1;
  const bytes = Number(match[1]) * unit;
  return Number.isSafeInteger(bytes) ? bytes : undefined;
}

/** sizeText writes bytes as a size term's value: in the largest binary unit that keeps them whole, as `10GiB`, else in bytes. */
export function sizeText(bytes: number) {
  for (const [unit, size] of [["TiB", 1024 ** 4], ["GiB", 1024 ** 3], ["MiB", 1024 ** 2], ["KiB", 1024]] as const) {
    if (bytes >= size && bytes % size === 0) return `${bytes / size}${unit}`;
  }
  return String(bytes);
}

/**
 * withTerm adds a term at the end of the text. A top level joined by `OR` is put in parentheses
 * first, as `OR` is not mixed with conditions side by side. A text that cannot be split is kept as
 * it is: one ending in a lone `\` would read the term into itself.
 */
export function withTerm(text: string, term: string) {
  const kept = text.trim();
  if (!kept) return term;
  const { or, problem } = tokenizeQuery(kept);
  return problem ? text : or ? `(${kept}) ${term}` : `${text.trimEnd()} ${term}`;
}

/**
 * termsMove is how far withTerm moves the text when it adds a term: one for the parenthesis it
 * opens, less the spaces it trims before the text.
 */
export function termsMove(text: string) {
  const kept = text.trim();
  return kept && tokenizeQuery(kept).or ? 1 - (text.length - text.trimStart().length) : 0;
}

/** replaceToken writes `replacement` in a token's place; the rest of the text keeps every character. */
function replaceToken(text: string, token: QueryToken, replacement: string) {
  return text.slice(0, token.start) + replacement + text.slice(token.end);
}

/**
 * withoutToken cuts a token out of the text, with the spaces after it, or before it when it ends the
 * text. An `AND` that joined it to the item before, or else to the item after, goes with it.
 */
export function withoutToken(text: string, token: QueryToken) {
  let before = text.slice(0, token.start);
  let after = text.slice(token.end).replace(/^\s+/, "");
  const joined = /(?:^|\s)AND\s*$/.exec(before);
  if (joined) before = before.slice(0, joined.index) + (joined[0].startsWith("AND") ? "" : " ");
  else after = after.replace(/^AND(?:\s+|$)/, "");
  if (!before.trim()) before = "";
  return after ? before + after : before.trimEnd();
}

/** withTerms writes `terms` in place of the first of `replaced` and cuts the rest; with none to replace they go at the end. */
export function withTerms(text: string, replaced: QueryToken[], terms: string[]) {
  const [first, ...rest] = [...replaced].sort((left, right) => left.start - right.start);
  // Cutting from the end keeps the earlier offsets true.
  const next = rest.reverse().reduce(withoutToken, text);
  if (!first) return terms.length ? withTerm(next, terms.join(" ")) : next;
  return terms.length ? replaceToken(next, first, terms.join(" ")) : withoutToken(next, first);
}

/** fieldTerms are the top-level terms on one field, as written, for which `test` holds. */
export function fieldTerms(tokens: QueryToken[], field: string, test: (token: TermToken) => boolean = () => true) {
  return tokens.filter((token): token is TermToken => token.kind === "term" && token.field === field && test(token));
}

/** plainTerm is a positive term whose match is values, as `env:prod,dev`. */
export function plainTerm(token: QueryToken): token is TermToken {
  return token.kind === "term" && !token.negated && termValues(token.match) !== undefined;
}

/** presenceTerm is `FIELD:*`, or `-FIELD:*` with `negated`. */
export function presenceTerm(token: QueryToken, negated: boolean): token is TermToken {
  return token.kind === "term" && token.match === "*" && Boolean(token.negated) === negated;
}

/** fieldValues are the values the plain positive terms on a field all allow, as the server reads them together. */
export function fieldValues(text: string, field: string) {
  const lists = fieldTerms(tokenizeQuery(text).tokens, field, plainTerm).map((token) => termValues(token.match) ?? []);
  return [...new Set(lists[0] ?? [])].filter((value) => lists.every((list) => list.includes(value)));
}

/** withFieldValues sets the plain positive term on a field to `FIELD:V1,V2`, or cuts it when no value is left. */
export function withFieldValues(text: string, field: string, values: string[]) {
  return withTerms(text, fieldTerms(tokenizeQuery(text).tokens, field, plainTerm), values.length ? [valuesTerm(field, values)] : []);
}

/** hasMissing says whether the text asks for paths without a field, `-FIELD:*`. */
export function hasMissing(text: string, field: string) {
  return fieldTerms(tokenizeQuery(text).tokens, field, (token) => presenceTerm(token, true)).length > 0;
}

/** withMissing adds or cuts `-FIELD:*`. */
export function withMissing(text: string, field: string, missing: boolean) {
  return withTerms(text, fieldTerms(tokenizeQuery(text).tokens, field, (token) => presenceTerm(token, true)), missing ? [`-${field}:*`] : []);
}

/**
 * withoutField is the text without a field's own top-level filters, its positive terms and its
 * `-FIELD:*`, as a count of that field's values leaves them out to count the values not chosen.
 */
export function withoutField(text: string, field: string) {
  return withTerms(text, fieldTerms(tokenizeQuery(text).tokens, field, (token) => !token.negated || token.match === "*"), []);
}

/** queryWords are the free text of the top level, which the list highlights. */
export function queryWords(text: string) {
  return tokenizeQuery(text).tokens.flatMap((token) => token.kind === "word" && token.text ? [token.text] : []);
}

/** utf16Offset is the UTF-16 offset of an offset in characters (code points) in text, as the server's error gives one. */
export function utf16Offset(text: string, codePoint: number) {
  let at = 0;
  for (let count = 0; count < codePoint && at < text.length; count++) at += charLength(text, at);
  return Math.min(at, text.length);
}

