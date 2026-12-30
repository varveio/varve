import { expect, it } from "vitest";
import type { components } from "../api/v1.gen";
import { fieldDisplay, fieldLines, filesText, patternGroups, plainWords, rowDisplay, share, sizeText, summaryView, titleParts } from "./patternNotation";

type Summary = components["schemas"]["PathPatterns"];
type Row = components["schemas"]["PathPatternRow"];
type Field = components["schemas"]["PathPatternField"];

function measure(file_count: number, size_bytes: number | null) {
  return { file_count, size_bytes, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0 };
}

/** field is one varying part with nothing known of it but what `given` says. */
function field(placeholder: number, type: Field["type"], given: Partial<Field> = {}): Field {
  return {
    placeholder, type, name: null, min: null, max: null, values: null, same_as_field: null, distinct: null, distinct_more_than: null,
    range_status: null, missing_count: null, fixed_width: null, calendar_timestamp: false, top_values: [], ...given,
  };
}

const top = (...values: [string, number][]) => values.map(([value, file_count]) => ({ value, file_count }));

function row(pattern: string, group: number, files: number, bytes: number, fields: Field[] = [], examples = [pattern]): Row {
  return { pattern, group, matched: measure(files, bytes), fields, examples };
}

function report(rows: Row[], extra: Partial<Summary> = {}): Summary {
  const files = rows.reduce((sum, item) => sum + (item.matched.file_count ?? 0), 0);
  const bytes = rows.reduce((sum, item) => sum + (item.matched.size_bytes ?? 0), 0);
  return {
    storage_id: "bk_d6jc2s8fctc5g3p2m7g0", inventory_id: "inv_d6jd41gfctc5g3p2m7j0", path: "runs/", observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z",
    algorithm_version: "sample-frozen-8", candidate_count: rows.length, coverage: "full", abstained: false, caps: [],
    sampled_file_count: files, subtree: measure(files, bytes), direct: measure(0, 0), covered: measure(files, bytes), outside: measure(0, 0),
    outside_unnamed_count: 0, outside_examples: [], descriptors: measure(0, 0), descriptor_files: [], immediate_folders: [], uncovered_branches: [],
    largest_files: [], rows, ...extra,
  };
}

it("writes each varying part as the command does", () => {
  expect(fieldDisplay(field(1, "hex_id", { distinct_more_than: 256 }))).toBe("{hex}");
  expect(fieldDisplay(field(1, "uuid"))).toBe("{id}");
  expect(fieldDisplay(field(1, "var", { distinct: 18, top_values: top(["results-dev", 2514], ["results-f24c", 2370]) }))).toBe("{name · 18 values}");
  expect(fieldDisplay(field(1, "var", { distinct: 2, top_values: top(["map_b", 40], ["map_a", 39]) }))).toBe("{map_a,map_b}");
  expect(fieldDisplay(field(1, "var", { distinct: 2, top_values: top(["results-13328f73915ceda9bb794caee2f662230c5a33b6", 121], ["results-test-full", 125]) }))).toBe("{name · 2 values}");
  expect(fieldDisplay(field(1, "relative_path", { distinct_more_than: 256 }))).toBe("{>256 paths}");
  expect(fieldDisplay(field(1, "relative_path", { distinct: 129 }))).toBe("{129 paths}");
  expect(fieldDisplay(field(1, "counter", { min: "001", max: "030", distinct: 30, range_status: "complete", fixed_width: 3 }))).toBe("{001..030}");
  expect(fieldDisplay(field(1, "counter", { min: "000", max: "776", distinct_more_than: 256, range_status: "incomplete", fixed_width: 3 }))).toBe("{000..776 · >256 values}");
  expect(fieldDisplay(field(1, "counter", { min: "1", max: "9", distinct: 3, range_status: "incomplete", top_values: top(["1", 2], ["9", 2], ["4", 1]) }))).toBe("{1,4,9}");
  expect(fieldDisplay(field(1, "short_code", { values: ["HG", "NA"], distinct: 2, top_values: top(["HG", 2], ["NA", 2]) }))).toBe("{HG,NA}");
  expect(fieldDisplay(field(1, "categorical", { name: "day", distinct: 40 }))).toBe("{40 values}");
  expect(fieldDisplay(field(1, "var"))).toBe("{name}");
  // One short value is that value: the part does not vary.
  expect(fieldDisplay(field(1, "var", { distinct: 1, top_values: top(["only", 4]) }))).toBe("only");
});

it("writes a row's pattern with its fields, and letters a part spelled as an earlier one", () => {
  const hex = field(1, "hex_id", { distinct: 40 });
  const aligner = field(3, "var", { distinct: 2, top_values: top(["map_b", 40], ["map_a", 39]) });
  const variant = field(2, "var", { distinct: 2, top_values: top(["aligner_map_b_with_a_long_name", 40], ["aligner_map_a_with_a_long_name", 39]) });
  expect(rowDisplay(row("results-{1}/{2}/{3}/sample_1.markdup.sorted.bam", 1, 79, 10, [hex, variant, aligner]))).toBe("results-{hex}/{name · 2 values}/{map_a,map_b}/sample_1.markdup.sorted.bam");

  const sample = field(1, "var", { distinct: 12 });
  expect(rowDisplay(row("{1}/qc/{2}.html", 1, 12, 10, [sample, field(2, "var", { distinct: 12, same_as_field: 1 })]))).toBe("{A=name · 12 values}/qc/{=A}.html");
});

it("splits a title into its text and its braces", () => {
  expect(titleParts("results-{hex}/{name · 2 values}/quant.sf")).toEqual([
    { text: "results-", brace: false }, { text: "{hex}", brace: true }, { text: "/", brace: false }, { text: "{name · 2 values}", brace: true }, { text: "/quant.sf", brace: false },
  ]);
});

it("says a pattern that ends in too many different paths in plain words, and leaves any other to its title", () => {
  expect(plainWords("{name · 18 values}/{>256 paths}")).toBe("18 different names at this level, with more than 256 different paths across them — too varied to spell out");
  expect(plainWords("{name · >256 values}/{12 paths}")).toBe("More than 256 different names at this level, with 12 different paths across them");
  // Without a level of names before it, only the paths are counted.
  expect(plainWords("{>256 paths}")).toBe("More than 256 different paths at this level — too varied to spell out");
  expect(plainWords("results-{hex}/{name · 2 values}/quant.sf")).toBeUndefined();
});

it("shows rows of one group as one pattern with its endings, and a pattern of one file as that file", () => {
  const sample = () => field(1, "var", { distinct: 30 });
  const groups = patternGroups([
    row("bam/{1}.bam", 1, 30, 9000, [sample()]),
    row("bam/{1}.bam.bai", 1, 30, 90, [sample()]),
    row("clips/ep-{1}.mp4", 2, 8, 8000, [field(1, "counter", { min: "01", max: "08", distinct: 8, range_status: "complete" })]),
    row("clips/ep-{1}.mp4.srt", 2, 8, 80, [field(1, "counter", { min: "01", max: "08", distinct: 8, range_status: "complete" })]),
    row("releases/app-{1}.tar.gz", 3, 8, 4000, [field(1, "counter", { min: "01", max: "08", distinct: 8, range_status: "complete" })]),
    row("releases/app-{1}.tar.gz.sha256", 3, 8, 40, [field(1, "counter", { min: "01", max: "08", distinct: 8, range_status: "complete" })]),
    row("notes/{1}.txt", 4, 1, 5, [field(1, "var", { distinct: 1, top_values: top(["a note of some length that is not short", 1]) })], ["notes/README.txt"]),
  ], false);

  expect(groups.map((group) => group.title)).toEqual([
    "per suffix: bam/{name · 30 values}{.bam,.bam.bai}",
    "per suffix: clips/ep-{01..08}{.mp4,.mp4.srt}",
    "per suffix: releases/app-{01..08}.tar{.gz,.gz.sha256}",
    "notes/README.txt",
  ]);
  expect(groups[0].amount).toEqual({ files: 60, bytes: 9090 });
  expect(groups[0].members).toEqual([{ suffix: ".bam", amount: { files: 30, bytes: 9000 } }, { suffix: ".bam.bai", amount: { files: 30, bytes: 90 } }]);
  expect(groups[1].members).toEqual([{ suffix: ".mp4", amount: { files: 8, bytes: 8000 } }, { suffix: ".mp4.srt", amount: { files: 8, bytes: 80 } }]);
  expect(groups[2].members).toEqual([{ suffix: ".gz", amount: { files: 8, bytes: 4000 } }, { suffix: ".gz.sha256", amount: { files: 8, bytes: 40 } }]);

  // Legacy stored summaries with warc/wat/wet in one group fall back to separate rows with exact measures.
  const legacy = patternGroups([
    row("crawl/wet/part-{1}.warc.wet.gz", 1, 3, 300),
    row("crawl/wat/part-{1}.warc.wat.gz", 1, 3, 200),
    row("crawl/warc/part-{1}.warc.gz", 1, 3, 100),
  ], false);
  expect(legacy.map((g) => ({ title: g.title, amount: g.amount, members: g.members }))).toEqual([
    { title: "crawl/wet/part-{1}.warc.wet.gz", amount: { files: 3, bytes: 300 }, members: [] },
    { title: "crawl/wat/part-{1}.warc.wat.gz", amount: { files: 3, bytes: 200 }, members: [] },
    { title: "crawl/warc/part-{1}.warc.gz", amount: { files: 3, bytes: 100 }, members: [] },
  ]);
});

it("distinguishes zero bytes from unknown sizes for both suffix groups and smaller patterns", () => {
  const unknown = (pattern: string) => ({ ...row(pattern, 2, 1, 0), matched: { ...measure(1, null), unsized_files: 1 } });
  const index = unknown("sample-{1}.bam.bai");
  const empty = row("sample-{1}.bam", 2, 1, 0);
  expect(patternGroups([index, empty], false)[0].amount).toEqual({ files: 2, bytes: 0 });

  const view = summaryView(report([row("run-{1}.log", 1, 300, 900), index, unknown("sample-{1}.bam")]), false);
  expect(view.view === "patterns" && view.smallerAmount).toEqual({ files: 2, bytes: null });
});

it("describes a row's varying parts as --fields does", () => {
  const lines = fieldLines(row("run-{1}/{2}/step-{3}.bin", 1, 60, 10, [
    field(1, "counter", { min: "01", max: "03", distinct: 3, range_status: "complete", top_values: top(["01", 20], ["02", 20], ["03", 20]) }),
    field(2, "var", { distinct: 12, top_values: top(["alpha", 30], ["beta", 10]) }),
    field(3, "counter", { min: "1", max: "9", distinct: 9, same_as_field: 1 }),
  ]));

  // Values that every hold the same files say so once; a part spelled as an earlier one is left out.
  expect(lines).toEqual([
    { brace: "{01,02,03}", kind: "number", detail: "3 values, 01..03, none missing · 20 files each", values: [] },
    { brace: "{name · 12 values}", kind: "name", detail: "12 values", values: [{ value: "alpha", files: 30 }, { value: "beta", files: 10 }] },
  ]);
  expect(fieldLines(row("{1}.bin", 1, 60, 10, [field(1, "counter", { min: "01", max: "30", distinct: 30, range_status: "complete", top_values: top(["01", 2], ["02", 2]) })])))
    .toEqual([{ brace: "{01..30}", kind: "number", detail: "30 values, 01..30, none missing · 2 files each", values: [] }]);
});

it("says what a range misses as --fields does", () => {
  const detail = (given: Partial<Field>) => fieldLines(row("chunk-{1}.json", 1, 6, 6, [field(1, "counter", { min: "1", max: "13", top_values: top(["1", 1], ["2", 2]), ...given })]))[0].detail;
  expect(detail({ distinct: 6, range_status: "incomplete", missing_count: 7 })).toBe("6 values, 1..13, 7 missing");
  expect(detail({ distinct_more_than: 256, range_status: "incomplete", missing_count: 12345 })).toBe("more than 256 values, 1..13, 12,345 missing");
  expect(detail({ distinct_more_than: 256, range_status: "incomplete" })).toBe("more than 256 values, 1..13, some missing");
  expect(detail({ distinct_more_than: 256, range_status: "unchecked" })).toBe("more than 256 values, 1..13, not checked for gaps");
  expect(detail({ distinct: 6 })).toBe("6 values, 1..13");
});

it("does not describe missing integers as gaps between dates or timestamps", () => {
  const date = field(1, "date_compact", { distinct: 6, min: "20261230", max: "20270104", range_status: "incomplete", missing_count: 8869 });
  const time = field(2, "counter", { distinct: 6, min: "20261230235958", max: "20261231000003", fixed_width: 14, calendar_timestamp: true, range_status: "incomplete" });
  const lines = fieldLines(row("day={1}/run-{2}.bin", 1, 6, 6, [date, time]));
  expect(lines.map((line) => line.detail)).toEqual(["6 values, 20261230..20270104", "6 values, 20261230235958..20261231000003"]);
});

it("writes sizes and shares as the command does", () => {
  expect([0, 1023, 1024, 113629008989, 10139744960530].map(sizeText)).toEqual(["0 B", "1023 B", "1.0 KiB", "105.8 GiB", "9.2 TiB"]);
  expect(sizeText(1024 * 1024 - 1)).toBe("1.0 MiB");
  expect(sizeText(null)).toBe("unknown");
  expect([share(38501, 63657), share(1, 1000), share(999, 1000), share(1000, 1000), share(0, 10), share(1, 0)]).toEqual(["60%", "<1%", ">99%", "100%", "0%", "n/a"]);
});

it("shows the patterns where those of 1% or more hold half the files and a quarter of the bytes", () => {
  const counter = () => field(1, "counter", { min: "001", max: "400", distinct_more_than: 256, range_status: "complete" });
  const answer = report([
    row("logs/{1}.log", 1, 400, 4000, [counter()]),
    row("meta/{1}.json", 2, 3, 3, [counter()]),
  ], {
    subtree: measure(500, 8000), covered: measure(403, 4003), outside: measure(97, 3997), outside_unnamed_count: 2, sampled_file_count: 499,
    caps: ["model_limit"],
    uncovered_branches: [
      { name: "raw", subtree: measure(90, 3900), covered: measure(0, 0), unexplained_bytes: 3900 },
      { name: "one", subtree: measure(1, 90), covered: measure(0, 0), unexplained_bytes: 90 },
    ],
  });
  const view = summaryView(answer, false);

  expect(view.view).toBe("patterns");
  if (view.view !== "patterns") return;
  expect(view.shown.map((group) => group.title)).toEqual(["logs/{001..400}.log"]);
  expect(view.smaller.map((group) => group.title)).toEqual(["meta/{001..400}.json"]);
  expect(view.smallerAmount).toEqual({ files: 3, bytes: 3 });
  expect([view.count, view.covered.files, view.sampled, view.outside.files, view.outsideUnnamed]).toEqual([2, 403, 499, 97, 2]);
  // Fewer patterns than an answer may hold, so none are past its limit; a folder of one file is no branch to open.
  expect(view.morePast).toBeUndefined();
  expect(view.branches).toEqual([{ name: "raw", bytes: 3900 }]);
  expect(view.example).toBe("logs/{1}.log");
});

it("leaves the folders to the list where the patterns do not sum the path up, and says the files directly in it and the largest", () => {
  const answer = report([row("x/{1}.txt", 1, 3, 3, [field(1, "var", { distinct: 3 })])], {
    abstained: true, subtree: measure(130, 1000), covered: measure(0, 0), outside: measure(130, 1000),
    immediate_folders: [
      { name: "tiny", subtree: measure(1, 0), pattern_confirmed: false },
      { name: "align", subtree: measure(83, 990), pattern_confirmed: true },
      { name: "quant", subtree: measure(35, 0), pattern_confirmed: null },
      { name: "pipeline_info", subtree: measure(6, 10), pattern_confirmed: false },
    ],
    largest_files: [{ path: "align/a.bam", size_bytes: 600, allocated_bytes: null }, { path: "align/b.bam", size_bytes: 300, allocated_bytes: null }, { path: "align/c.bam", size_bytes: 90, allocated_bytes: null }],
  });
  const view = summaryView(answer, false);

  expect(view.view).toBe("folders");
  if (view.view !== "folders") return;
  expect(view.found).toBe(0);
  // Two rows of one suffix group are one pattern, as the command counts them.
  const pair = summaryView({ ...answer, covered: measure(6, 6), rows: [row("x/{1}.bam", 1, 3, 3, [field(1, "var", { distinct: 3 })]), row("x/{1}.bam.bai", 1, 3, 3, [field(1, "var", { distinct: 3 })])] }, false);
  expect(pair.view === "folders" && pair.found).toBe(1);
  // A Bucket's files directly in the path are those in no folder listed.
  expect(view.direct).toEqual({ files: 5, bytes: 0 });
  expect(view.allDirect).toBe(false);
  expect(view.largest.map((file) => file.path)).toEqual(["align/a.bam", "align/b.bam"]);
});

it("says a path with no file is empty, and one whose files are all directly in it", () => {
  expect(summaryView(report([], { abstained: true }), false).view).toBe("empty");

  const flat = summaryView(report([], { abstained: true, subtree: measure(4, 40), outside: measure(4, 40), covered: measure(0, 0), direct: measure(4, 40) }), false);
  expect(flat.view === "folders" && [flat.allDirect, flat.direct?.files]).toEqual([true, 4]);
});

it("keeps a Bucket's direct size unknown when only its folders have recorded lengths", () => {
  const subtree = { ...measure(3, 100), unsized_files: 2 };
  const view = summaryView(report([], {
    abstained: true, subtree, outside: subtree, direct: { ...measure(2, null), unsized_files: 2 },
    immediate_folders: [{ name: "data", subtree: measure(1, 100), pattern_confirmed: false }],
  }), false);
  expect(view.view === "folders" && view.direct).toEqual({ files: 2, bytes: null });
});

it("reads a Filesystem's figures as space on disk", () => {
  const onDisk = (files: number, allocated: number) => ({ ...measure(files, 1), allocated_bytes: allocated });
  const view = summaryView(report([], { abstained: true, subtree: onDisk(4, 16384), outside: onDisk(4, 16384), covered: onDisk(0, 0), direct: onDisk(1, 4096), immediate_folders: [{ name: "a", subtree: onDisk(3, 12288), pattern_confirmed: null }] }), true);

  expect(view.total).toEqual({ files: 4, bytes: 16384 });
  expect(view.view === "folders" && view.direct).toEqual({ files: 1, bytes: 4096 });
});

it("shows the pattern of empty files, though their folders' own blocks take space on disk", () => {
  const onDisk = (files: number, allocated: number) => ({ ...measure(files, 0), allocated_bytes: allocated });
  const parts = { ...row("set-{1}/part-{2}.csv", 1, 90, 0), matched: onDisk(90, 0) };
  const view = summaryView(report([parts], { subtree: onDisk(90, 12288), covered: onDisk(90, 0), outside: onDisk(0, 0), direct: onDisk(0, 0), other_entries: onDisk(0, 12288) }), true);

  expect(view.view).toBe("patterns");
});

/**
 * linesOf writes a view as the lines `varve patterns` prints under its header, less the lines the
 * page leaves to its list of the folder's contents, the folders table and the `Next:` line, and,
 * above the folders, the largest patterns, which the page draws with every other one (PatternMap).
 */
function linesOf(view: ReturnType<typeof summaryView>): string[] {
  const size = view.onDisk ? "ON DISK" : "SIZE";
  if (view.view === "empty") return ["No files here."];
  const dominant = view.view === "patterns" && view.dominant ? [`One file is ${share(view.dominant.bytes, view.total.bytes)} of the bytes: ${view.dominant.path} (${sizeText(view.dominant.bytes)})`] : [];
  if (view.view === "folders") {
    return [
      view.found === 0 ? "No pattern repeats here." : `${view.found === 1 ? "1 pattern holds" : `${view.found} patterns hold`} ${share(view.covered.files, view.total.files)} of the files · ${share(view.covered.bytes, view.total.bytes)} of the bytes, too few to sum it up`,
      view.allDirect ? `All ${filesText(view.direct!.files)} are directly in this folder, in no folder under it.` : `${filesText(view.direct!.files)} directly in this folder · ${sizeText(view.direct!.bytes)}`,
      `Largest files: ${view.largest.map((file) => `${file.path} (${sizeText(file.bytes)})`).join(", ")}`,
    ];
  }
  return [
    `${view.count} patterns hold ${filesText(view.covered.files)} (${share(view.covered.files, view.total.files)}) · ${sizeText(view.covered.bytes)} (${share(view.covered.bytes, view.total.bytes)}) · from ${view.sampled} sampled names`,
    `FILES ${size} PATTERN`,
    ...view.shown.flatMap((group) => [
      `${group.amount.files} ${sizeText(group.amount.bytes)} ${group.title}`,
      ...(group.members.length > 0 ? [group.members.map((member) => `${member.suffix} ${filesText(member.amount.files)} · ${sizeText(member.amount.bytes)}`).join(" | ")] : []),
    ]),
    `Outside all ${view.count} patterns: ${filesText(view.outside.files)} · ${sizeText(view.outside.bytes)}${view.branches.length > 0 ? ` · largest share in ${view.branches.map((branch) => `${branch.name}/ (${sizeText(branch.bytes)})`).join(", ")}` : ""}`,
    ...dominant,
    `e.g. ${view.example}`,
  ];
}

// Golden cases: each `testdata/summary-NAME.json` is a `getPathPatterns` answer of a small local
// Filesystem record and `summary-NAME.txt` what `varve patterns` printed for the same path, both
// taken from the built binary, the text from its second line on. To renew them, ask both again.
const answers = import.meta.glob<Summary>("./testdata/summary-*.json", { eager: true, import: "default" });
const printed = import.meta.glob<string>("./testdata/summary-*.txt", { eager: true, query: "?raw", import: "default" });

it.each(Object.keys(answers).map((file) => file.replace(/\.json$/, "")))("writes %s as varve patterns prints it", (name) => {
  const [header, ...body] = printed[`${name}.txt`].trimEnd().split("\n").map((line) => line.trim().replace(/ {2,}/g, " "));
  const view = summaryView(answers[`${name}.json`], true);
  // The table of folders is the list under the card, the patterns above it are the map's, and `Next:` is a command.
  const heads = body.findIndex((line) => / FOLDER$/.test(line));
  const patterns = heads < 0 ? -1 : body.findIndex((line) => / PATTERN$/.test(line));
  let folders = false;
  const kept = body.filter((line, index) => {
    folders = index === heads || (folders && /^\d+ \S+ \S+ \S+\//.test(line));
    return !folders && !(patterns >= 0 && index >= patterns && index < heads) && !line.startsWith("Next: ");
  });

  expect(header).toMatch(new RegExp(` ${filesText(view.total.files)} · ${sizeText(view.total.bytes)} on disk$`));
  expect(linesOf(view)).toEqual(kept);
});

it("spells a short list of numbers and text in byte order, as the command does", () => {
  const mixed = field(1, "var", { distinct: 4, top_values: top(["01", 4], ["9999", 3], ["00098", 2], ["000ab", 1]) });
  expect(fieldDisplay(mixed)).toBe("{00098,000ab,01,9999}");
  expect(fieldDisplay(field(1, "var", { distinct: 3, top_values: top(["10", 1], ["9", 1], ["01", 1]) }))).toBe("{01,9,10}");
});
