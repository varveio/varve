/// <reference types="vite/client" />

import { expect, it, vi } from "vitest";
import { varveCommand } from "./lib/command";
import { countOf } from "./lib/count";
import { isSlug, SLUG_SHAPE } from "./lib/slug";
import { aboutShare } from "./location/PatternMap";
import { amountOf, sizeLabel } from "./overview/cost";
import { formatBytes, shareLabel, unsizedNote } from "./paths/metrics";
import { bucketNoun, storageLabel } from "./storage/storageLabels";

// Each rule the browser shows one answer by has one owner. The tables hold what the owner says;
// the last test finds a second copy of the rule in another source file.

// The first three cases are TestFormatBytes of internal/cli/text_test.go; keep them alike.
it.each([
  [55845312266240, "50.8 TiB"],
  [(1 << 20) - 51, "1.0 MiB"],
  [1152, "1.1 KiB"],
  [0, "0 B"],
  [512, "512 B"],
  [1000, "1000 B"],
  [1023, "1023 B"],
  [4096, "4.0 KiB"],
  [1_048_524, "1023.9 KiB"],
  [12 * 1024, "12.0 KiB"],
  [113_600_000_000, "105.8 GiB"],
  [2 ** 60, "1.0 EiB"],
])("writes %i bytes as the command line does: %s", (bytes, text) => {
  expect(formatBytes(bytes)).toBe(text);
  expect(sizeLabel(bytes, true)).toBe(`≥${text}`);
});

it("writes an unknown size as a dash, or as the word the caller gives", () => {
  expect([formatBytes(null), formatBytes(null, "unknown"), sizeLabel(null, true)]).toEqual(["—", "unknown", "—"]);
});

// The counts are those of `du`'s note, "69 files under mix: have no recorded length and are not in SIZE".
it.each([
  ["every length known", "logical", { size_bytes: 99955000, unsized_files: 0 }, undefined],
  ["some lengths unknown", "logical", { size_bytes: 599762848, unsized_files: 69 }, "Sizes exclude 69 files with no recorded length."],
  ["every length unknown", "logical", { size_bytes: null, unsized_files: 1400 }, "Sizes exclude 1,400 files with no recorded length."],
  ["an empty file beside an unknown length", "logical", { size_bytes: 0, unsized_files: 1 }, "Sizes exclude 1 file with no recorded length."],
  ["a list that shows both sizes", undefined, { size_bytes: 307, unsized_files: 4 }, "Sizes exclude 4 files with no recorded length."],
  ["a storage that shows space on disk", "allocated", { size_bytes: 307, unsized_files: 4 }, undefined],
  ["nothing measured", "logical", null, undefined],
] as const)("says how many files a size leaves out: %s", (_, basis, measure, note) => {
  expect(unsizedNote(basis, measure)).toBe(note);
});

it.each([
  [0, 1000, "0%"],
  [1, 1000, "<1%"],
  [4, 1000, "<1%"],
  [7, 1000, "1%"],
  [10, 1000, "1%"],
  [994, 1000, "99%"],
  [995, 1000, ">99%"],
  [999, 1000, ">99%"],
  [38501, 63657, "60%"],
  [1000, 1000, "100%"],
  [0, 0, "—"],
  [null, 10, "—"],
])("writes %s of %s as %s", (part, whole, text) => {
  expect(shareLabel(part, whole)).toBe(text);
});

// An estimated share is `estimatedShare` of internal/cli/summary_estimate.go: these are its answers.
it.each([
  [0, "~0%"],
  [0.001, "<1%"],
  [0.0049, "<1%"],
  [0.005, "~1%"],
  [0.41, "~41%"],
  [0.75, "~75%"],
  [0.994, "~99%"],
  [0.996, "~100%"],
  [1, "~100%"],
])("writes an estimated share of %s as the command line does: %s", (share, text) => {
  expect(aboutShare(share)).toBe(text);
});

it("reads a part's amount in the chosen measure", () => {
  const part = { allocated_bytes: 8192, size_bytes: 5000, file_count: 3 };
  const cost = { monthly_usd: "1.250000" } as Parameters<typeof amountOf>[3];
  expect([
    amountOf(part, "bytes", "allocated"), amountOf(part, "bytes", "logical"), amountOf(part, "bytes", "length"),
    amountOf(part, "objects", "allocated"), amountOf(part, "cost", "length", cost), amountOf(part, "cost", "length", null),
    amountOf({ size_bytes: 1, file_count: null }, "bytes", "allocated"),
  ]).toEqual([8192, 5000, 5000, 3, 1.25, null, null]);
});

const here = { hostname: "localhost", origin: "http://localhost:7400" };
const elsewhere = { hostname: "varve.example.org", origin: "https://varve.example.org" };

it.each([
  [["show", "work:my runs/it's"], "posix", `varve show 'work:my runs/it'\\''s'`],
  [["show", "work:my runs/"], "windows", `varve show "work:my runs/"`],
  [["storage", "add", "/explicit/path"], "posix", "varve storage add /explicit/path"],
  [["inventory", "create", { value: "", missing: "SLUG" }], "posix", "varve inventory create SLUG"],
] as const)("writes the command %j for a %s shell, naming the server on another machine alone", (words, system, line) => {
  expect(varveCommand([...words], { location: here, system })).toEqual({ shown: line, full: line, remote: false });
  expect(varveCommand([...words], { location: elsewhere, system })).toEqual({ shown: line, full: `${line} --endpoint https://varve.example.org`, remote: true });
});

it("names the server in every command of a line", () => {
  expect(varveCommand(["storage", "add", "s3://lab"], { location: elsewhere, system: "posix", then: [["inventory", "create", "lab"]] }).full)
    .toBe("varve storage add s3://lab --endpoint https://varve.example.org && varve inventory create lab --endpoint https://varve.example.org");
});

it("takes the slug rule of the contract", async () => {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: string, encoding: "utf8"): string }>("node:fs");
  const openapi = readFileSync("../api/v1/openapi.yaml", "utf8");
  const schema = openapi.slice(openapi.indexOf("\n    Slug:\n"));
  expect(/pattern: '([^']+)'/.exec(schema)![1]).toBe(SLUG_SHAPE.source);
  expect(["work", "a.b_c-d", "a".repeat(222), "a".repeat(223), "-a", "a-", "A", "xx_00000000000000000000", ""].map(isSlug))
    .toEqual([true, true, true, false, false, false, false, false, false]);
});

it("names each provider's Bucket", () => {
  expect((["s3", "gcs", "azblob"] as const).map((provider) => [storageLabel("bucket", provider), bucketNoun(provider)]))
    .toEqual([["S3 bucket", "bucket"], ["GCS bucket", "bucket"], ["Azure container", "container"]]);
});

it("counts things in words", () => {
  expect([countOf(0, "path"), countOf(1, "path"), countOf(2402, "path"), countOf(2, "entry", "entries")])
    .toEqual(["0 paths", "1 path", "2,402 paths", "2 entries"]);
});

// The words of a share, and a rounded percentage put into words; a bar's width computed from other calls is not one.
const SHARE_COPY = /under 1%["`]|["`](?:<1|>99)%["`]|\$\{Math\.round\((?:[^()`]|\([^()`]*\))*\)\}%/;

it.each([
  'const words = `${part === 0 ? "0%" : percent < 1 ? "under 1%" : `${Math.round(percent)}%`} of ${name}`;',
  "const words = `${Math.round((part / whole) * 100)}% of ${name}`;",
  'if (value > 0 && value < 1) return "<1%";',
])("finds a second share rule in %s", (line) => {
  expect(line).toMatch(SHARE_COPY);
});

const sources = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}", "!./**/*.fixture.ts", "!./**/*Fixture.ts", "!./test/**", "!./api/*.gen.ts"], {
  eager: true,
  import: "default",
  query: "?raw",
});

it.each<[string, RegExp, string[]]>([
  // record/query.ts writes a size as a query takes it, `10GiB`, which is not a figure to read.
  ["a size in binary units", /\}iB|[[,] *"KiB"|\/=? *1024\b.*toFixed/, ["./paths/metrics.ts", "./record/query.ts"]],
  ["what a size leaves out", /with no recorded length/, ["./paths/metrics.ts"]],
  ["a share in words", SHARE_COPY, ["./location/PatternMap.tsx", "./paths/metrics.ts"]],
  // A literal that is a command, or one with a value put into it; a sentence that names a command is not a copy.
  ["a varve command", /"varve (?:storage|inventory|du|show|patterns|register|refresh|find|ls|search)\b|`varve (?:storage|inventory|du|show|patterns|register|refresh|find|ls|search)\b[^`\n]*\$\{|--endpoint \$\{/, ["./lib/command.ts"]],
  ["an age in words", /\} ago\b/, ["./paths/RelativeTime.tsx", "./record/model.ts"]],
  ["a choice between a part's two sizes", /\? *[\w.]*\ballocated_bytes(?: \?\? null)? *: *[\w.]*\bsize_bytes/, ["./overview/cost.tsx"]],
  ["a provider's noun", /"Azure container"|\? *"container" *: *"bucket"/, ["./storage/storageLabels.ts"]],
  ["the shape of a slug or an ID", /\[a-z0-9\._-\]\{0,220\}|\[a-z0-9\._-\]\*\[a-z0-9\]|\[0-9a-v\]\{20\}/, ["./lib/slug.ts"]],
])("writes %s in its one owner", (_, copy, owners) => {
  // Comments may name a command or a unit; only code is a copy.
  const code = (source: string) => source.replace(/\/\*[\s\S]*?\*\/|(?<=^|\s)\/\/.*$/gm, "");
  expect(Object.entries(sources).filter(([, source]) => copy.test(code(source))).map(([path]) => path).sort()).toEqual(owners);
});
