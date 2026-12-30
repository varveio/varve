import { expect, it } from "vitest";
import type { components } from "../api/v1.gen";
import { fieldDisplay, fieldLines, filesText, patternGroups, rowDisplay, summaryView } from "./patternNotation";
import { formatBytes, shareLabel } from "../paths/metrics";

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
    distinct_numbers: null, range_status: null, missing_count: null, missing_examples: [], fixed_width: null, calendar_timestamp: false, top_values: [], ...given,
  };
}

const top = (...values: [string, number][]) => values.map(([value, file_count]) => ({ value, file_count }));

function row(pattern: string, group: number, files: number, bytes: number, fields: Field[] = [], examples = [pattern]): Row {
  return { pattern, group, matched: measure(files, bytes), combination_count: null, possible_combination_count: null, fields, examples };
}

function report(rows: Row[], extra: Partial<Summary> = {}): Summary {
  const files = rows.reduce((sum, item) => sum + (item.matched.file_count ?? 0), 0);
  const bytes = rows.reduce((sum, item) => sum + (item.matched.size_bytes ?? 0), 0);
  return {
    storage_id: "bk_d6jc2s8fctc5g3p2m7g0", inventory_id: "inv_d6jd41gfctc5g3p2m7j0", path: "runs/", observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z",
    algorithm_version: "sample-frozen-8", candidate_count: rows.length, coverage: "full", abstained: false, caps: [],
    sampled_file_count: files, subtree: measure(files, bytes), direct: measure(0, 0), covered: measure(files, bytes), outside: measure(0, 0),
    outside_unnamed_count: 0, outside_folder_marker_count: 0, outside_skipped_count: 0, outside_examples: [], descriptors: measure(0, 0), descriptor_files: [], immediate_folders: [], uncovered_branches: [], next_folder: null,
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
  expect(fieldDisplay(field(1, "counter", { min: "1", max: "05", distinct: 8, distinct_numbers: 5, range_status: "complete" }))).toBe("{1..05 · 8 spellings}");
  expect(fieldDisplay(field(1, "date_compact", { min: "20240101", max: "20240112", distinct: 11, range_status: "incomplete", missing_count: 1 }))).toBe("{20240101..20240112 · 11 values}");
  expect(fieldDisplay(field(1, "date_iso", { name: "day", min: "2024-01-01", max: "2024-01-31", distinct: 31, range_status: "complete" }))).toBe("{2024-01-01..2024-01-31}");
  expect(fieldDisplay(field(1, "counter", { min: "1", max: "9", distinct: 3, range_status: "incomplete", top_values: top(["1", 2], ["9", 2], ["4", 1]) }))).toBe("{1,4,9}");
  expect(fieldDisplay(field(1, "short_code", { values: ["HG", "NA"], distinct: 2, top_values: top(["HG", 2], ["NA", 2]) }))).toBe("{HG,NA}");
  expect(fieldDisplay(field(1, "categorical", { name: "day", distinct: 40 }))).toBe("{40 values}");
  expect(fieldDisplay(field(1, "var"))).toBe("{name}");
  // A list writes a name's own backslash as the pattern does, and is not used where it could not be read back.
  expect(fieldDisplay(field(1, "var", { distinct: 2, top_values: top(["a\\b", 4], ["c", 4]) }))).toBe("{a\\\\b,c}");
  expect(fieldDisplay(field(1, "var", { distinct: 2, top_values: top(["a=1", 4], ["c", 4]) }))).toBe("{name · 2 values}");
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

  // Braces of the names are escaped, and the {1} within an escape is no placeholder.
  expect(rowDisplay(row("a\\u{1}b-\\{{1}\\}.bin", 1, 30, 10, [field(1, "counter", { min: "01", max: "30", distinct: 30, range_status: "complete" })]))).toBe("a\\u{1}b-\\{{01..30}\\}.bin");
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

it("describes a row's varying parts as --values does", () => {
  const lines = fieldLines(row("run-{1}/{2}/step-{3}.bin", 1, 60, 10, [
    field(1, "counter", { min: "01", max: "03", distinct: 3, range_status: "complete", top_values: top(["01", 20], ["02", 20], ["03", 20]) }),
    field(2, "var", { distinct: 12, top_values: top(["alpha", 30], ["beta", 10]) }),
    field(3, "counter", { min: "1", max: "9", distinct: 9, same_as_field: 1 }),
  ]));

  // Values that every hold the same files say so once; a part spelled as an earlier one is left out.
  expect(lines).toEqual([
    { brace: "{01,02,03}", kind: "number", detail: "3 values in 01..03, none missing · 20 files each", values: [] },
    { brace: "{name · 12 values}", kind: "name", detail: "12 values", values: [{ value: "alpha", files: 30 }, { value: "beta", files: 10 }] },
  ]);
  expect(fieldLines(row("{1}.bin", 1, 60, 10, [field(1, "counter", { min: "01", max: "30", distinct: 30, range_status: "complete", top_values: top(["01", 2], ["02", 2]) })])))
    .toEqual([{ brace: "{01..30}", kind: "number", detail: "30 values in 01..30, none missing · 2 files each", values: [] }]);
});

it("says what a range misses as --values does", () => {
  const detail = (given: Partial<Field>, type: Field["type"] = "counter") => fieldLines(row("chunk-{1}.json", 1, 9, 9, [field(1, type, { min: "01", max: "13", top_values: top(["01", 1], ["02", 2]), ...given })]))[0].detail;
  expect(detail({ distinct: 11, range_status: "incomplete", missing_count: 2, missing_examples: ["06", "09"] })).toBe("11 values in 01..13, 2 missing: 06, 09");
  expect(detail({ distinct_more_than: 256, range_status: "incomplete", missing_count: 12345, missing_examples: ["06", "09"] })).toBe("more than 256 values in 01..13, 12,345 missing, e.g. 06, 09");
  expect(detail({ distinct_more_than: 256, range_status: "unchecked" })).toBe("more than 256 values in 01..13, not checked for gaps");
  // Values that are no sequence lack nothing.
  expect(detail({ distinct: 6 })).toBe("6 values in 01..13");
  expect(detail({ distinct: 8, distinct_numbers: 5, range_status: "complete", missing_count: 0 })).toBe("8 spellings of 5 numbers in 01..13, none missing");
  expect(detail({ distinct: 11, min: "20240101", max: "20240112", range_status: "incomplete", missing_count: 1, missing_examples: ["20240106"] }, "date_compact")).toBe("11 dates in 20240101..20240112, 1 missing: 20240106");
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

it("sums a path up by its files less the folder markers, and by them all where the markers are not known", () => {
  const rows = [row("run-{1}.log", 1, 40, 40)];
  const holds = (markers: number | null) => summaryView(report(rows, { subtree: measure(100, 40), covered: measure(40, 40), outside: measure(60, 0), outside_unnamed_count: 60, outside_folder_marker_count: markers }), false).view;
  expect(holds(60)).toBe("patterns");
  expect(holds(null)).not.toBe("patterns");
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
 * page leaves to its list of the folder's contents, the folders table, and the `Key:` and `Next:` lines, and,
 * above the folders, the largest patterns, which the page draws with every other one (PatternMap).
 * The command escapes the braces of an example; the page, which draws no notation there, does not.
 */
function linesOf(view: ReturnType<typeof summaryView>): string[] {
  const size = view.onDisk ? "ON DISK" : "SIZE";
  if (view.view === "empty") return ["No files here."];
  const dominant = view.view === "patterns" && view.dominant ? [`One file is ${shareLabel(view.dominant.bytes, view.total.bytes, "n/a")} of the bytes: ${view.dominant.path} (${formatBytes(view.dominant.bytes, "unknown")})`] : [];
  if (view.view === "folders") {
    return [
      view.found === 0 ? "No pattern repeats here." : `${view.found === 1 ? "1 pattern holds" : `${view.found} patterns hold`} ${shareLabel(view.covered.files, view.total.files, "n/a")} of the files · ${shareLabel(view.covered.bytes, view.total.bytes, "n/a")} of the bytes, too few to sum it up`,
      view.allDirect ? `All ${filesText(view.direct!.files)} are directly in this folder, in no folder under it.` : `${filesText(view.direct!.files)} directly in this folder · ${formatBytes(view.direct!.bytes, "unknown")}`,
      `Largest files: ${view.largest.map((file) => `${file.path} (${formatBytes(file.bytes, "unknown")})`).join(", ")}`,
    ];
  }
  return [
    `${view.count} patterns hold ${filesText(view.covered.files)} (${shareLabel(view.covered.files, view.total.files, "n/a")}) · ${formatBytes(view.covered.bytes, "unknown")} (${shareLabel(view.covered.bytes, view.total.bytes, "n/a")}) · from ${view.sampled} sampled names`,
    `FILES ${size} PATTERN${view.shown.length > 1 ? " (largest first)" : ""}`,
    ...view.shown.flatMap((group, index) => [
      `${group.amount.files} ${formatBytes(group.amount.bytes, "unknown")} ${group.title}`,
      ...(group.members.length > 0 ? [group.members.map((member) => `${member.suffix} ${filesText(member.amount.files)} · ${formatBytes(member.amount.bytes, "unknown")}`).join(" | ")] : []),
      ...(index === 0 ? [`e.g. ${view.example!.replace(/[\\{}]/g, "\\$&")}`] : []),
    ]),
    `Outside all ${view.count} patterns: ${filesText(view.outside.files)} · ${formatBytes(view.outside.bytes, "unknown")}${view.branches.length > 0 ? ` · largest share in ${view.branches.map((branch) => `${branch.name}/ (${formatBytes(branch.bytes, "unknown")})`).join(", ")}` : ""}`,
    ...dominant,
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
  // The table of folders is the list under the card, the patterns above it are the map's, `Key:` explains the notation, and `Next:` is a command.
  const heads = body.findIndex((line) => / FOLDER$/.test(line));
  const patterns = heads < 0 ? -1 : body.findIndex((line) => / PATTERN( |$)/.test(line));
  let folders = false;
  const kept = body.filter((line, index) => {
    folders = index === heads || (folders && /^\d+ \S+ \S+ \S+\//.test(line));
    return !folders && !(patterns >= 0 && index >= patterns && index < heads) && !line.startsWith("Key: ") && !line.startsWith("Next: ");
  });

  expect(header).toMatch(new RegExp(` ${filesText(view.total.files)} · ${formatBytes(view.total.bytes, "unknown")} on disk$`));
  expect(linesOf(view)).toEqual(kept);
});

it("spells a short list of numbers and text in byte order, as the command does", () => {
  const mixed = field(1, "var", { distinct: 4, top_values: top(["01", 4], ["9999", 3], ["00098", 2], ["000ab", 1]) });
  expect(fieldDisplay(mixed)).toBe("{00098,000ab,01,9999}");
  expect(fieldDisplay(field(1, "var", { distinct: 3, top_values: top(["10", 1], ["9", 1], ["01", 1]) }))).toBe("{01,9,10}");
});
