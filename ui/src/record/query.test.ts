import { describe, expect, it } from "vitest";
import golden from "../../../api/v1/spec/api/filter-query.golden.json";
import fileGolden from "../../../api/v1/spec/api/usage-query.golden.json";
import { BUILTINS, fieldValues, hasMissing, orItems, quoteValue, queryReady, queryWords, sizeBytes, sizeProblem, sizeText, syntaxHint, tagField, termValues, tokenizeQuery, utf16Offset, valuesTerm, withFieldTerms, withFieldValues, withMissing, withoutField, withoutToken, withTerms } from "./query";

type GoldenRow = { query: string; tokens?: Array<{ start: number; end: number; kind: string; field?: string; negated?: boolean }>; error?: { start: number; end: number } };

/** codePointOffset is the offset in characters (code points) of a UTF-16 offset in text, as the golden table gives one. */
function codePointOffset(text: string, offset: number) {
  return [...text.slice(0, offset)].length;
}

/** BROWSER_REFUSALS are the golden tables' refused queries that the browser refuses too: those it cannot split, and those whose size or time ends at a space. */
const BROWSER_REFUSALS = [
  "(a:b", "a:b)", "\"unclosed",
  "file_size:>=1.2 TiB env:prod", "sigma size:1 GiB..2 GiB", "-size:>10 k", "(size:>9 EiB)", "é modified:>now-1d 4h 30m", "registered:<1d 4h", "refreshed:now-42 s..now",
  "é modified:>2026-11-25 16:48 UTC env:prod", "modified:2026-11-25 16:48:05..now", "refreshed:<2026-11-25 UTC", "(registered:2026-11-25..2026-11-26 10:00Z)",
  "ext:bam file_size:>=1.2 TiB", "modified:>now-1d 4h", "modified:<=2026-11-25 16:48",
];

/** goldenRows are the rows of both golden tables, of paths queries and of a usage report's, which split alike. */
const goldenRows = [...golden.rows, ...fileGolden.rows] as GoldenRow[];

// A word the server reserves and the browser does not know would be read as a tag's key here.
it("reserves the words the server does", () => {
  expect([...BUILTINS].sort()).toEqual(golden.words);
});

describe("tokenizeQuery", () => {
  // The golden table's offsets are characters (code points), as the server's are; the browser's are UTF-16.
  it.each(goldenRows.filter((row) => row.tokens).map((row) => [row.query, row] as const))("splits %j as the server does", (query, row) => {
    const { tokens, problem } = tokenizeQuery(query);
    expect(problem).toBeUndefined();
    expect(tokens.map((token) => ({ start: codePointOffset(query, token.start), end: codePointOffset(query, token.end), kind: token.kind, ...(token.kind === "term" ? { field: token.field } : {}), ...(token.kind !== "word" && token.negated ? { negated: true } : {}) }))).toEqual(row.tokens);
  });

  // Only an unclosed quote or parenthesis, a lone \, or a size or time cut at a space stops the browser; where it does, it points where the server does.
  const refused = goldenRows.filter((row) => row.error);
  it("refuses the golden table's queries it can tell are mistakes, and only those", () => {
    expect(refused.filter((row) => tokenizeQuery(row.query).problem).map((row) => row.query)).toEqual(BROWSER_REFUSALS);
  });
  it.each(refused.filter((row) => BROWSER_REFUSALS.includes(row.query)).map((row) => [row.query, row] as const))("refuses %j where the server does", (query, row) => {
    const { problem } = tokenizeQuery(query);
    expect([codePointOffset(query, problem!.start), codePointOffset(query, problem!.end)]).toEqual([row.error!.start, row.error!.end]);
  });

  // Any text splits without throwing, and every span lies in it, between characters.
  it("keeps its spans in the text for any text", () => {
    const pieces = [..."ab:-@,.*\"\\()<>=_ \t", "OR", "AND", "direct:", "é", "😀", "\u0000", "\ud83d"];
    let seed = 1;
    // A small linear congruential generator keeps every run the same.
    const next = (below: number) => (seed = (seed * 1103515245 + 12345) % 2 ** 31) % below;
    const between = (text: string, at: number) => at >= 0 && at <= text.length && !(/[\ud800-\udbff]/.test(text[at - 1] ?? "") && /[\udc00-\udfff]/.test(text[at] ?? ""));
    for (let run = 0; run < 5000; run++) {
      const text = Array.from({ length: next(12) }, () => pieces[next(pieces.length)]).join("");
      const { tokens, problem } = tokenizeQuery(text);
      for (const { start, end } of problem ? [problem, ...tokens] : tokens) {
        expect(between(text, start) && between(text, end) && start <= end, `${JSON.stringify(text)} at ${start}..${end}`).toBe(true);
      }
    }
  });

  // The server's words are the same (TestSpacedQuantity, internal/pathquery/quantities_test.go).
  it("refuses a size or a time that goes on after a space, with the forms that say it", () => {
    for (const [query, form] of [
      ["file_size:>=1.2 TiB", "\"1.2 TiB\" or 1.2TiB"], ["on_disk:\"10\" GiB", "\"10 GiB\" or 10GiB"], ["size:1GiB..2 GiB", "\"2 GiB\" or 2GiB"], ["size:1 GiB..2 GiB", "\"1 GiB\" or 1GiB"],
      ["modified:>now-1d 4h 30 m x", "\"now-1d 4h 30 m\" or now-1d4h30m"], ["registered:<1d 4h", "\"now-1d 4h\" or now-1d4h"],
      ["modified:>2026-11-25 16:48", "\"2026-11-25 16:48 UTC\" or 2026-11-25T16:48:00Z"], ["modified:>2026-11-25 16:48Z UTC", "\"2026-11-25 16:48 UTC\" or 2026-11-25T16:48:00Z"],
      ["modified:2026-11-25..2026-11-26 10:00 UTC", "\"2026-11-26 10:00 UTC\" or 2026-11-26T10:00:00Z"], ["modified:>2026-11-25 16:48:05.25 UTC", "2026-11-25T16:48:05.25Z"],
      ["modified:>2026-11-25 16:48+02:00", "2026-11-25T16:48:00+02:00"], ["modified:>2026-11-25 UTC", "2026-11-25"],
    ]) expect(tokenizeQuery(query).problem?.message).toBe(`a value ends at a space: write ${form}`);
    for (const query of ["size:>10 \"GiB\"", "size:>10GiB B", "size:>10 Ti", "size:>10 5", "files:>10 k", "env:10 GiB", "@n:>10 GiB", "\"size\":10 GiB", "modified:>now-1d 4", "modified:>2026-12-01 4h", "modified:>now-1d AND 4h", "size:>\"1.2 TiB\"",
      "modified:>\"2026-11-25 16:48 UTC\"", "modified:>2026-11-25 \"16:48\"", "modified:>2026-11-25 AND 16:48", "modified:>2026-11-25 25:00", "modified:>2026-11-25 utc", "modified:>now UTC", "env:2026-11-25 16:48"]) {
      expect(tokenizeQuery(query).problem, query).toBeUndefined();
    }
  });

  it("refuses unclosed quotes and parentheses, and leaves every other mistake to the server", () => {
    expect(tokenizeQuery("x\\").problem).toBeDefined();
    for (const query of ["a b OR c", "x:", "-tmp", "is:file"]) expect(tokenizeQuery(query).problem).toBeUndefined();
  });

  it("says the key a term's field names, and whether it is a tag, an attribute or a built-in, set on the path or effective", () => {
    const terms = (query: string) => tokenizeQuery(query).tokens.map((token) => token.kind === "term" ? { key: token.key, on: token.on, direct: token.direct, negated: token.negated } : token.kind);
    expect(terms("env:prod @task.exit:1 size:>1G \"size\":big direct:env:prod -direct:owner:* direct:\"size\":x cost:1")).toEqual([
      { key: "env", on: "tag", direct: undefined, negated: undefined },
      { key: "task.exit", on: "attribute", direct: undefined, negated: undefined },
      { key: "size", on: "builtin", direct: undefined, negated: undefined },
      { key: "size", on: "tag", direct: undefined, negated: undefined },
      { key: "env", on: "tag", direct: true, negated: undefined },
      { key: "owner", on: "tag", direct: true, negated: true },
      { key: "size", on: "tag", direct: true, negated: undefined },
      { key: "cost", on: "builtin", direct: undefined, negated: undefined },
    ]);
  });

  it("keeps a term's match as written, and reads a word's quotes and escapes", () => {
    expect(tokenizeQuery("café env:\"a b\",c \"exit code\" a\\*b").tokens).toEqual([
      { kind: "word", start: 0, end: 4, text: "café" },
      { kind: "term", start: 5, end: 16, field: "env", key: "env", on: "tag", match: "\"a b\",c" },
      { kind: "word", start: 17, end: 28, text: "exit code" },
      { kind: "word", start: 29, end: 33, text: "a*b" },
    ]);
    expect(queryWords("sigma env:prod \"exit code\" (a OR b)")).toEqual(["sigma", "exit code"]);
  });

  it("converts the server's offsets in characters to the browser's", () => {
    const query = "café a OR b";
    expect(utf16Offset(query, 7)).toBe(7);
    expect(utf16Offset(query, 9)).toBe(9);
    expect(utf16Offset("a:😀 b OR c", 6)).toBe(7);
    expect(utf16Offset("a:😀 b OR c", 8)).toBe(9);
    expect(codePointOffset("a:😀 b OR c", 7)).toBe(6);
    expect(utf16Offset("😀 x", 99)).toBe(4);
  });
});

describe("values", () => {
  it("quotes what the syntax would read, and reads it back to the letter", () => {
    for (const value of ["prod", "s3://x", "a b", "a,b", "(x)", "say \"hi\"", "a*", "back\\slash", ">5", "<", "1..2", "", "café"]) {
      expect(termValues(quoteValue(value))).toEqual([value]);
      const { tokens } = tokenizeQuery(valuesTerm("env", [value, "dev"]));
      expect(tokens).toHaveLength(1);
      expect(tokens[0].kind === "term" && termValues(tokens[0].match)).toEqual([value, "dev"]);
    }
    expect(quoteValue("prod")).toBe("prod");
    expect(quoteValue("a b")).toBe("\"a b\"");
    expect(quoteValue("x\"y\\")).toBe("\"x\\\"y\\\\\"");
  });

  it("reads values only from a list, never a comparison, range or wildcard", () => {
    expect(termValues("prod,dev")).toEqual(["prod", "dev"]);
    for (const match of ["*", "my-*", ">5", "1..2", "", "a,,b"]) expect(termValues(match)).toBeUndefined();
  });

  it("knows a draft that is still waiting for a value", () => {
    for (const draft of ["env:", "env:prod,", "size:>=", "@n:1..", "\"open", "(a:b", "a:1 OR", "a:1 OR ", "a:1 AND", "a:1 (", "a:1 -", "OR"]) expect(queryReady(draft)).toBe(false);
    for (const draft of ["env:prod", "size:>=1GiB", "sigma", "(a:b OR c:d)", ""]) expect(queryReady(draft)).toBe(true);
  });
});

describe("splices", () => {
  it("removes an item with the space beside it, and keeps the rest of the text as typed", () => {
    const text = "env:prod  -stage:tmp sigma";
    const [first, second, third] = tokenizeQuery(text).tokens;
    expect(withoutToken(text, first)).toBe("-stage:tmp sigma");
    expect(withoutToken(text, second)).toBe("env:prod  sigma");
    expect(withoutToken(text, third)).toBe("env:prod  -stage:tmp");
    expect(withTerms(text, [first, third], ["env:dev"])).toBe("env:dev  -stage:tmp");
    expect(withTerms(text, [], ["size:>=1GiB"])).toBe("env:prod  -stage:tmp sigma size:>=1GiB");
    expect(withTerms("a:x OR b:y", [], ["c:z"])).toBe("(a:x OR b:y) c:z");
    // A term after a lone \ would be read into it.
    expect(withTerms("atlas \\", [], ["c:z"])).toBe("atlas \\");
    expect(withTerms("(a:x OR b:y)", [], ["c:z"])).toBe("(a:x OR b:y) c:z");
    expect(withTerms("(a:x OR b:y) OR c:z", [], ["d:w"])).toBe("((a:x OR b:y) OR c:z) d:w");
    expect(withTerms("-a:x OR b:y", [], ["c:z"])).toBe("(-a:x OR b:y) c:z");
  });

  it("sets the plain term on a field, leaving its other conditions alone", () => {
    const text = "sigma env:prod -env:tmp env:my-*";
    expect(fieldValues(text, "env")).toEqual(["prod"]);
    expect(withFieldValues(text, "env", ["prod", "a b"])).toBe("sigma env:prod,\"a b\" -env:tmp env:my-*");
    expect(withFieldValues(text, "env", [])).toBe("sigma -env:tmp env:my-*");
    expect(withFieldValues("sigma", "\"size\"", ["big"])).toBe("sigma \"size\":big");
    expect(withFieldValues("env:a env:b", "env", ["c"])).toBe("env:c");
  });

  it("adds and removes a missing key", () => {
    expect(hasMissing("-owner:* x", "owner")).toBe(true);
    expect(withMissing("x", "owner", true)).toBe("x -owner:*");
    expect(withMissing("-owner:* x", "owner", false)).toBe("x");
  });

  it("leaves out a field's own filters for a count of its values", () => {
    expect(withoutField("env:prod sigma -env:* env:my-* -env:tmp @env:x", "env")).toBe("sigma -env:tmp @env:x");
  });

  it("puts terms in place of a field's own filters, where the first was, or at the end", () => {
    expect(withFieldTerms("ext:bam env:prod file_size:>1GiB", "file_size", ["file_size:>=1MiB", "file_size:<64MiB"])).toBe("ext:bam env:prod file_size:>=1MiB file_size:<64MiB");
    expect(withFieldTerms("modified:>=2026-01-01 ext:bam modified:<2026-02-01", "modified", ["modified:<now-90d"])).toBe("modified:<now-90d ext:bam");
    expect(withFieldTerms("-ext:* -ext:gz", "ext", ["ext:bam"])).toBe("ext:bam -ext:gz");
    expect(withFieldTerms("a:1 OR b:2", "env", ["env:prod"])).toBe("(a:1 OR b:2) env:prod");
  });

  it("lists the items of a top level joined by OR, and nothing for any other", () => {
    const texts = (text: string) => orItems(text)?.map((token) => text.slice(token.start, token.end));
    expect(texts("env:prod OR env:dev")).toEqual(["env:prod", "env:dev"]);
    expect(texts("(a:1 OR a:2) OR b:3")).toEqual(["(a:1 OR a:2)", "b:3"]);
    expect(texts("(a:1 OR a:2)")).toBeUndefined();
    expect(texts("a:1 a:2")).toBeUndefined();
    expect(texts("a:1 OR \"b")).toBeUndefined();
  });

  it("cuts an AND with the term it joined", () => {
    const cut = (text: string, index: number) => withoutToken(text, tokenizeQuery(text).tokens[index]);
    expect(cut("env:prod AND stage:x", 0)).toBe("stage:x");
    expect(cut("env:prod AND stage:x", 1)).toBe("env:prod");
    expect(cut("a:1 AND b:2 AND c:3", 1)).toBe("a:1 AND c:3");
    expect(cut("a:1 \"AND\" b:2", 0)).toBe("\"AND\" b:2");
    expect(withFieldValues("env:prod AND stage:x", "env", [])).toBe("stage:x");
    expect(withoutField("stage:x AND env:prod", "env")).toBe("stage:x");
  });

  it("reads repeated terms on a field as the values they all allow", () => {
    expect(fieldValues("env:prod env:dev", "env")).toEqual([]);
    expect(fieldValues("env:prod,dev env:prod", "env")).toEqual(["prod"]);
    expect(fieldValues("env:prod,dev", "env")).toEqual(["prod", "dev"]);
  });

  it("reads a size between two bytes as a bound on whole ones", () => {
    expect(sizeBytes("1.1k")).toBe(1127n);
    expect(sizeBytes("x")).toBeUndefined();
  });

  it("writes sizes it reads back, in the largest whole binary unit", () => {
    for (const bytes of [0n, 1500n, 1024n ** 2n, 10n * 1024n ** 3n, 3n * 1024n ** 4n, 9n * 1024n ** 5n, 7n * 1024n ** 6n, 2n ** 63n - 1n]) expect(sizeBytes(sizeText(bytes))).toBe(bytes);
    expect(sizeText(10n * 1024n ** 3n)).toBe("10GiB");
    expect(sizeText(9n * 1024n ** 5n)).toBe("9PiB");
    expect(sizeText(7n * 1024n ** 6n)).toBe("7EiB");
    expect(sizeText(1500n)).toBe("1500B");
  });

  it("says why a text is no size: it is too large, or not of the form", () => {
    expect(sizeProblem("8PiB")).toBeUndefined();
    expect(sizeProblem("8EiB")).toBe("Too large: a size is under 8 EiB");
    expect(sizeProblem("8 gigs")).toBe("Use a size such as 500MiB or 10GiB");
  });
});

describe("tagField", () => {
  it("quotes a reserved word and a response's name, and nothing else", () => {
    expect(tagField("size")).toBe('"size"');
    expect(tagField("size_bytes")).toBe('"size_bytes"');
    expect(tagField("file-size")).toBe('"file-size"');
    expect(tagField("team.owner")).toBe("team.owner");
  });
});

it("rewrites a comparison written as other languages write it, and leaves this language's own alone", () => {
  expect(syntaxHint("pipeline=sigma")).toBe("pipeline:sigma");
  expect(syntaxHint("status == failed sigma")).toBe("status:failed sigma");
  expect(syntaxHint("cost > 50")).toBe("cost:>50");
  // The rewrite is a query the server takes: a value with a space is joined.
  expect(syntaxHint("size > 50 GiB sigma")).toBe("size:>50GiB sigma");
  expect(syntaxHint("modified > 2026-11-25 16:48 UTC sigma")).toBe("modified:>2026-11-25T16:48:00Z sigma");
  expect(syntaxHint('owner = "Ana Diaz" size>=1GiB')).toBe('owner:"Ana Diaz" size:>=1GiB');
  for (const query of ["env:prod size:>10GiB", "@task.exit-code:137", "sigma", 'note:"a = b"', ""]) expect(syntaxHint(query)).toBeUndefined();
});
