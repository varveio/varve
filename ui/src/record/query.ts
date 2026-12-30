import type { components } from "../api/v1.gen";
import { KEY } from "./fields";
import { DATE, comparedSpan, isDurationForm, isSizeForm, parseSize, type QuantitySpan } from "./quantities";

/**
 * A query is a filter in Varve's search syntax, the text of the search bar, sent as
 * `PathFilter.query`: `env:prod @task.exit-code:137,143 -stage:tmp size:>1GiB sigma`. The server
 * reads it (api/v1/spec/api/schemas/PathFilter.md#query); the browser only finds where each item
 * of its top level starts and ends, which field a term names and the text of its match. Chips say
 * the items by these tokens, and the pickers and the sent text rewrite items in place by them, so
 * their spans must agree with the golden table,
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
  "path", "size", "file_size", "on_disk", "files", "modified", "registered", "refreshed", "refresh", "registration_method", "automatic", "ext", "direct", "cost", "is", "has",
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
export function literal(raw: string) {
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

/** SIZE_FIELDS and TIME_FIELDS are the built-in fields whose values are sizes and times. */
export const SIZE_FIELDS = ["size", "file_size", "on_disk"];
const TIME_FIELDS = ["modified", "registered", "refreshed"];

/** SpacedValue is a size or a time that goes on after a space, from its start to its end in the query, and the forms that say it, the last with no space. */
type SpacedValue = Span & { forms: string[] };

const CLOCK = /^((?:[01][0-9]|2[0-3]):[0-5][0-9])(:[0-5][0-9](?:\.[0-9]{1,9})?)?(Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])?$/;
const isUTC = (word: string | undefined) => word === "UTC" || word === "Z";

/**
 * clockedForms reads on from a date through a time of day and its zone, UTC where it has none, as in
 * `2026-11-25 16:48 UTC`: the forms that say the time, and how many of the words are of it. A date
 * is in UTC already, so one with a zone alone is the date.
 */
function clockedForms(date: string, words: string[]): { forms: string[]; count: number } | undefined {
  if (!DATE.test(date) || !words.length) return undefined;
  if (isUTC(words[0])) return { forms: [date], count: 1 };
  const clock = CLOCK.exec(words[0]);
  if (!clock) return undefined;
  const [, minute, second, zone = "Z"] = clock;
  const instant = `${date}T${minute}${second ?? ":00"}${zone}`;
  return {
    forms: second === undefined && zone === "Z" ? [`"${date} ${minute} UTC"`, instant] : [instant],
    count: zone === "Z" && isUTC(words[1]) ? 2 : 1,
  };
}

/**
 * spacedValue finds the value of a size or time term that goes on in the words after it, as
 * `size:>1.2 TiB` copied from a table does: read apart, it is 1.2 bytes and a word to look for. So
 * does a date and the time of day after it, which would be a condition on a tag. The server refuses
 * the same (`parser.spaced`, internal/pathquery/parse.go).
 */
function spacedValue(text: string, lexemes: Lexeme[], index: number): SpacedValue | undefined {
  const token = item(text, lexemes[index]);
  if (token.kind !== "term" || token.on !== "builtin") return undefined;
  const size = SIZE_FIELDS.includes(token.key);
  if (!size && !TIME_FIELDS.includes(token.key)) return undefined;
  const operator = /^[<>]=?/.exec(token.match)?.[0].length ?? 0;
  const from = operator || token.match.lastIndexOf("..") < 0 ? operator : token.match.lastIndexOf("..") + 2;

  const words: string[] = [];
  for (const lexeme of lexemes.slice(index + 1)) {
    if (lexeme.kind !== "item") break;
    const word = text.slice(lexeme.start, lexeme.end);
    // The low end of a range ends at its two dots.
    const low = word.split("..", 1)[0];
    words.push(low);
    if (low !== word) break;
  }
  const upTo = (count: number, forms: string[]): SpacedValue => ({
    start: token.end - token.match.length + from, end: lexemes[index + count].start + words[count - 1].length, forms,
  });

  let joined = literal(token.match.slice(from));
  const clocked = size ? undefined : clockedForms(joined, words);
  if (clocked) return upTo(clocked.count, clocked.forms);
  let found: SpacedValue | undefined;
  let count = 0;
  // The parts of a duration are at most two words apart.
  for (let at = 0; at < words.length && at < count + 2; at++) {
    joined += ` ${words[at]}`;
    if (!(size ? isSizeForm(joined) : isDurationForm(joined))) continue;
    count = at + 1;
    const whole = size || joined.startsWith("now-") ? joined : `now-${joined}`;
    found = upTo(count, [`"${whole}"`, whole.replaceAll(" ", "")]);
  }
  return found;
}

/** topLevel splits a query into its top-level items, those joined by `OR` apart, and says whether any `OR` joins them. */
function topLevel(text: string): { tokens: QueryToken[]; or: boolean; problem?: QueryProblem } {
  const lexemes = lex(text);
  if (!Array.isArray(lexemes)) return { tokens: [], or: false, problem: lexemes };

  const tokens: QueryToken[] = [];
  const open: Lexeme[] = [];
  let or = false;
  for (const [index, lexeme] of lexemes.entries()) {
    const spaced = lexeme.kind === "item" ? spacedValue(text, lexemes, index) : undefined;
    if (spaced) return { tokens: [], or: false, problem: { start: spaced.start, end: spaced.end, message: `a value ends at a space: write ${spaced.forms.join(" or ")}` } };
    if (lexeme.kind === "open") open.push(lexeme);
    else if (lexeme.kind === "close") {
      const from = open.pop();
      if (!from) return { tokens: [], or: false, problem: { start: lexeme.start, end: lexeme.end, message: "this ) closes no (" } };
      if (!open.length) tokens.push({ kind: "group", start: from.start, end: lexeme.end, ...(from.negated ? { negated: true } : {}) });
    } else if (open.length || lexeme.kind === "and") continue;
    else if (lexeme.kind === "or") or = true;
    else tokens.push(item(text, lexeme));
  }
  const unclosed = open.at(-1);
  if (unclosed) return { tokens: [], or: false, problem: { start: unclosed.start, end: unclosed.end, message: "this ( is not closed" } };
  return { tokens, or };
}

/**
 * tokenizeQuery splits a query into its top-level items. A top level joined by `OR` is one group
 * from its first item to its last, and `or` is set; `AND` joins and is no item. Everything but an
 * unclosed quote or parenthesis, and a size or time cut at a space, is left for the server to judge.
 */
export function tokenizeQuery(text: string): { tokens: QueryToken[]; or?: true; problem?: QueryProblem } {
  const { tokens, or, problem } = topLevel(text);
  if (problem) return { tokens, problem };
  if (or && tokens.length) return { tokens: [{ kind: "group", start: tokens[0].start, end: tokens.at(-1)!.end }], or: true };
  return { tokens };
}

/** orItems are the items of a top level joined by `OR`, as `a:1 OR a:2`; undefined where no `OR` joins it. */
export function orItems(text: string) {
  const { tokens, or, problem } = topLevel(text);
  return or && !problem ? tokens : undefined;
}

/**
 * readsAutomatic reports whether a query reads `automatic` or `registration_method` anywhere, which
 * has its paths include the automatic registrations (`PathFilter.query`).
 */
export function readsAutomatic(text: string) {
  return querySpans(text).some((span) => span.part === "key" && /^(?:automatic|registration_method):$/.test(text.slice(span.start, span.end)));
}

/** QuerySpan is a run of a query's text as the bar draws it: a field, a value, or an operator. */
type QuerySpan = Span & { part: "key" | "value" | "op" | "join" };

/**
 * querySpans splits a query's text for the bar to draw: each term's field up to its `:`, its
 * values, and the operators `-`, `>`, `>=`, `<`, `<=`, `..`, `,` and `*` between them; free words;
 * and `OR`, `AND` and parentheses, which join. Text the lexer cannot split is one value.
 */
export function querySpans(text: string): QuerySpan[] {
  const lexemes = lex(text);
  if (!Array.isArray(lexemes)) return [{ start: 0, end: text.length, part: "value" }];

  return lexemes.flatMap((lexeme): QuerySpan[] => {
    const { start, end } = lexeme;
    if (lexeme.kind !== "item") return [{ start, end, part: "join" }];
    const head = TERM_HEAD.exec(text.slice(start, end));
    if (!head?.groups) return [{ start, end, part: "value" }];
    const minus = head.groups.minus.length;
    const spans: QuerySpan[] = minus ? [{ start, end: start + minus, part: "op" }] : [];
    spans.push({ start: start + minus, end: start + head[0].length, part: "key" });
    // The match: operators outside quotes, and the values between them.
    let at = start + head[0].length;
    let from = at;
    let quoted = false;
    const close = () => {
      if (at > from) spans.push({ start: from, end: at, part: "value" });
    };
    while (at < end) {
      const operator = quoted ? undefined : /^(?:>=|<=|\.\.|[<>,*])/.exec(text.slice(at, end))?.[0];
      if (operator) {
        close();
        spans.push({ start: at, end: at + operator.length, part: "op" });
        at += operator.length;
        from = at;
      } else {
        if (text[at] === "\\") at++;
        else if (text[at] === "\"") quoted = !quoted;
        at++;
      }
    }
    close();
    return spans;
  });
}

/**
 * queryReady says whether a draft is worth asking about while it is typed: it splits into items,
 * no term is still waiting for its value, as `env:`, `env:prod,` and `size:>=` are, and it does not
 * end in a join waiting for what follows: `OR`, `AND`, `(` or a lone `-`.
 */
export function queryReady(text: string) {
  const { tokens, problem } = tokenizeQuery(text);
  const lexemes = lex(text);
  if (problem || !Array.isArray(lexemes)) return false;
  const end = lexemes.at(-1);
  if (end && (end.kind === "or" || end.kind === "and" || end.kind === "open" || text.slice(end.start, end.end) === "-")) return false;
  return tokens.every((token) => token.kind !== "term" || !/(?:^|,|\.\.|^[<>]=?)$/.test(token.match));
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

/** sizeBytes reads a typed size as the least whole bytes not below it, or nothing: a bound by either is the same. */
export function sizeBytes(text: string) {
  return parseSize(text)?.low;
}

/** sizeProblem says why a typed text is no size; undefined for a size. */
export function sizeProblem(text: string) {
  if (parseSize(text)) return undefined;
  return isSizeForm(text) ? "Too large: a size is under 8 EiB" : "Use a size such as 500MiB or 10GiB";
}

/**
 * sizeText writes bytes as a size term's value: in the largest binary unit that keeps them whole, as
 * `10GiB`, else in bytes, as `1500B`. It always has a unit, so that no word after it is read as one.
 */
export function sizeText(bytes: bigint) {
  for (const [unit, size] of [["EiB", 1024n ** 6n], ["PiB", 1024n ** 5n], ["TiB", 1024n ** 4n], ["GiB", 1024n ** 3n], ["MiB", 1024n ** 2n], ["KiB", 1024n]] as const) {
    if (bytes >= size && bytes % size === 0n) return `${bytes / size}${unit}`;
  }
  return `${bytes}B`;
}

/** SizeBand is a band of file sizes, `UsageSizeBand`. */
export type SizeBand = components["schemas"]["UsageSizeBand"];

/** SIZE_BAND_TERMS are the terms of a files query that keep the files of each size band, as `UsageSizeBand` writes them. */
export const SIZE_BAND_TERMS: Record<SizeBand, string[]> = {
  "empty": ["file_size:0"],
  "under_16_kib": ["file_size:>0", "file_size:<16KiB"],
  "16_kib_to_1_mib": ["file_size:>=16KiB", "file_size:<1MiB"],
  "1_mib_to_64_mib": ["file_size:>=1MiB", "file_size:<64MiB"],
  "64_mib_and_over": ["file_size:>=64MiB"],
};

/** valueTerms keeps what has `value` of a field, or, for an empty value, what has none: `KEY:value` or `-KEY:*`. */
export function valueTerms(field: string, value: string) {
  return [value === "" ? `-${field}:*` : valuesTerm(field, [value])];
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
 * withFieldTerms puts `terms` in place of a field's own top-level filters, its positive terms and
 * its `-FIELD:*`, as a click on one of a field's values replaces the field's filter.
 */
export function withFieldTerms(text: string, field: string, terms: string[]) {
  return withTerms(text, fieldTerms(tokenizeQuery(text).tokens, field, (token) => !token.negated || token.match === "*"), terms);
}

/** ReadSpan reads one value of a field as the span it stands for, or nothing. */
type ReadSpan = (value: string) => QuantitySpan | undefined;

/**
 * rangeOf is the range a positive term on a field allows, all of it for `*`. It is undefined for a
 * match it cannot read, as `now-90d`, or that nothing meets.
 */
function rangeOf(match: string, read: ReadSpan) {
  const range = match === "*" ? {} : comparedSpan(match, (value) => read(literal(value)));
  return range === "none" ? undefined : range;
}

/**
 * withRange narrows the text to a range of a field, as a click on a bar or a band does: its
 * `terms` go beside the field's own, so the result is never wider than the query was, and the
 * field's positive terms the range lies inside go, an earlier click's range among them. A term
 * whose value `read` cannot read stays.
 */
export function withRange(text: string, field: string, terms: string[], read: ReadSpan) {
  const greater = (one?: bigint, two?: bigint) => one === undefined || (two !== undefined && two > one) ? two : one;
  const lesser = (one?: bigint, two?: bigint) => one === undefined || (two !== undefined && two < one) ? two : one;
  const ranges = tokenizeQuery(terms.join(" ")).tokens.map((token) => token.kind === "term" && !token.negated ? rangeOf(token.match, read) : undefined);
  const range = ranges.every((each) => each !== undefined) ? ranges.reduce((all, each) => ({ low: greater(all.low, each.low), high: lesser(all.high, each.high) }), {}) : undefined;
  // A term the range lies inside: the range's ends are each within the term's.
  const inside = (token: TermToken) => {
    const term = range && !token.negated ? rangeOf(token.match, read) : undefined;
    return term !== undefined && range !== undefined
      && (term.low === undefined || (range.low !== undefined && range.low >= term.low))
      && (term.high === undefined || (range.high !== undefined && range.high <= term.high));
  };
  return withTerms(text, fieldTerms(tokenizeQuery(text).tokens, field, inside), terms);
}

/**
 * withoutField is the text without a field's own top-level filters, its positive terms and its
 * `-FIELD:*`, as a count of that field's values leaves them out to count the values not chosen.
 */
export function withoutField(text: string, field: string) {
  return withFieldTerms(text, field, []);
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

/** joinSpaced writes each size or time that goes on after a space with no space, `size:>50 GiB` as `size:>50GiB`. */
function joinSpaced(text: string): string {
  const lexemes = lex(text);
  if (!Array.isArray(lexemes)) return text;
  const index = lexemes.findIndex((lexeme, at) => lexeme.kind === "item" && spacedValue(text, lexemes, at));
  if (index < 0) return text;
  const { start, end, forms } = spacedValue(text, lexemes, index)!;
  return joinSpaced(text.slice(0, start) + forms.at(-1) + text.slice(end));
}

/**
 * syntaxHint rewrites a query that compares as other languages do, `key=value`, `key == value` or
 * `size > 50GiB`, into this one's `key:value` and `size:>50GiB`; undefined where it has none of
 * those. Such a query is valid, as words to look for, so nothing refuses it: an empty result
 * offers the rewrite.
 */
export function syntaxHint(query: string): string | undefined {
  const rewritten = query
    .replace(/(^|\s)([A-Za-z@][\w.@-]*)\s*={1,2}\s*("[^"]*"|[^\s"]+)/g, "$1$2:$3")
    .replace(/(^|\s)([A-Za-z@][\w.@-]*)\s*(>=|<=|>|<)\s*([^\s"]+)/g, "$1$2:$3$4");
  return rewritten === query ? undefined : joinSpaced(rewritten);
}
