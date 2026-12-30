import { expect, it } from "vitest";
import type { components } from "../api/v1.gen";
import { type Component, partLabel, patternMap } from "./patternMap";

type Summary = components["schemas"]["PathPatterns"];
type Field = components["schemas"]["PathPatternField"];

const measure = (files: number, bytes: number) => ({ file_count: files, size_bytes: bytes, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0 });

function field(placeholder: number, extra: Partial<Field> = {}): Field {
  return { placeholder, name: null, type: "counter", min: "001", max: "300", values: null, same_as_field: null, distinct: null, distinct_more_than: 256, distinct_numbers: null, range_status: "complete", missing_count: 0, missing_examples: [], fixed_width: 3, calendar_timestamp: false, top_values: [], ...extra };
}

const row = (pattern: string, group: number, files: number, bytes: number, fields: Field[], examples: string[] = []) => ({ pattern, group, matched: measure(files, bytes), combination_count: null, possible_combination_count: null, fields, examples });

function answer(extra: Partial<Summary>): Summary {
  return {
    storage_id: "bk_00000000000000000000", inventory_id: "inv_00000000000000000000", path: "", observed_at: "2026-11-24T03:10:00.000000000Z", current_through: "2026-11-24T03:10:00.000000000Z",
    algorithm_version: "sample-frozen-17", candidate_count: 1, coverage: "full", abstained: false, caps: [], sampled_file_count: 100,
    subtree: measure(1000, 100_000), direct: measure(0, 0), covered: measure(0, 0), outside: measure(0, 0), outside_unnamed_count: 0, outside_folder_marker_count: 0, outside_skipped_count: 0,
    outside_examples: [], descriptors: measure(0, 0), descriptor_files: [], immediate_folders: [], uncovered_branches: [], next_folder: null, largest_files: [], rows: [],
    ...extra,
  };
}

const text = (component: Component | undefined) => component?.map((piece) => "text" in piece ? piece.text : piece.same ? "=" : `<${partLabel(piece.field).text}>`).join("");
const path = (components: Component[]) => components.map(text).join("/");

it("gives each top folder its patterns and what no pattern matches, so the parts add up to the path", () => {
  const map = patternMap(answer({
    outside: measure(460, 33_000),
    immediate_folders: [{ name: "a", subtree: measure(600, 60_000), pattern_confirmed: null }, { name: "b", subtree: measure(300, 30_000), pattern_confirmed: null }, { name: "c", subtree: measure(90, 9_000), pattern_confirmed: null }],
    rows: [row("a/x/f-{1}.bin", 1, 400, 50_000, [field(1)]), row("b/{1}.bin", 2, 140, 17_000, [field(1)])],
  }), false);

  expect(map.within).toEqual([]);
  expect(map.sections.map((section) => [section.folder, section.total, section.outside])).toEqual([
    ["a", { files: 600, bytes: 60_000 }, { files: 200, bytes: 10_000 }],
    ["b", { files: 300, bytes: 30_000 }, { files: 160, bytes: 13_000 }],
  ]);
  expect(map.sections[0].folders.map((folder) => [path(folder.path), folder.lines.map((line) => text(line.name))])).toEqual([["x", ["f-<001 – 300>.bin"]]]);
  expect(map.bare).toEqual([{ name: "c", amount: { files: 90, bytes: 9_000 } }]);
  // The files directly in the path: 460 unmatched, less 200, 160 and 90.
  expect(map.outside).toEqual({ files: 10, bytes: 1_000 });
});

/** disk is a Filesystem's measure: files, and the space they and any folders among them take. */
const disk = (files: number, allocated: number) => ({ file_count: files, size_bytes: files, allocated_bytes: allocated, unsized_files: 0, unmeasured_entries: 0 });
const file = (path: string, allocated: number) => ({ path, size_bytes: 1, allocated_bytes: allocated });

it("never counts a Filesystem folder's own blocks as its unmatched files' size", () => {
  // a/ holds 100 files of 400 KiB, 2 of them unmatched, and 264 KiB of folders; b/ is a branch the answer sizes;
  // c/ has more unmatched files than the answer names; two more files lie directly in the path, one in a pattern there.
  const map = patternMap(answer({
    subtree: disk(260, 1_400_000), other_entries: disk(0, 300_000), direct: disk(3, 9_000),
    outside: disk(63, 84_096), abstained: false,
    outside_examples: [file("a/README.md", 4_096), file("a/x/_SUCCESS", 0), file("c/1.txt", 4_096)],
    uncovered_branches: [{ name: "b", subtree: disk(60, 200_000), covered: disk(10, 30_000), unexplained_bytes: 40_000 }],
    immediate_folders: [{ name: "a", subtree: disk(100, 664_000), pattern_confirmed: null }, { name: "b", subtree: disk(60, 200_000), pattern_confirmed: null }, { name: "c", subtree: disk(97, 400_000), pattern_confirmed: null }],
    rows: [row("a/x/f-{1}.bin", 1, 98, 1, [field(1)]), row("b/{1}.bin", 2, 10, 1, [field(1)]), row("c/{1}.bin", 3, 87, 1, [field(1)]), row("top-{1}.log", 4, 2, 1, [field(1)])]
      .map((each, index) => ({ ...each, matched: disk(each.matched.file_count, [395_904, 30_000, 350_000, 8_000][index]) })),
  }), true);

  expect(map.sections.map((section) => [section.folder, section.total?.bytes, section.outside])).toEqual([
    ["a", 664_000, { files: 2, bytes: 4_096 }],
    ["c", 400_000, { files: 10, bytes: null }],
    ["b", 200_000, { files: 50, bytes: 40_000 }],
    [undefined, undefined, undefined],
  ]);
  // Directly in the path: 3 files of 9,000 bytes, less the 2 of 8,000 the pattern there holds.
  expect(map.outside).toEqual({ files: 1, bytes: 1_000 });
});

it("reads the names of a pattern past its escapes, so a folder with braces is the one the answer sizes", () => {
  const map = patternMap(answer({
    immediate_folders: [{ name: "{set}\\v2", subtree: measure(300, 60_000), pattern_confirmed: null }],
    rows: [row("\\{set\\}\\\\v2/a\\u{1}-{1}.bin", 1, 300, 60_000, [field(1)])],
  }), false);

  expect(map.sections.map((section) => [section.folder, section.total])).toEqual([["{set}\\v2", { files: 300, bytes: 60_000 }]]);
  expect(text(map.sections[0].folders[0].lines[0].name)).toBe("a\u0001-<001 – 300>.bin");
  expect(map.bare).toEqual([]);
});

it("gives a Filesystem's unmatched files directly in the path the whole of what is outside the patterns", () => {
  const map = patternMap(answer({
    subtree: disk(241, 14_972_000), other_entries: disk(0, 262_144), direct: disk(1, 0), outside: disk(1, 0),
    immediate_folders: [{ name: "year=2025", subtree: disk(240, 14_967_904), pattern_confirmed: null }],
    rows: [{ ...row("year=2025/part-{1}.parquet", 1, 240, 1, [field(1)]), matched: disk(240, 14_709_856) }],
  }), true);

  expect(map.sections.map((section) => section.outside)).toEqual([{ files: 0, bytes: 0 }]);
  expect(map.outside).toEqual({ files: 1, bytes: 0 });
});

it("says the folders every pattern repeats once, as wide as the widest, and claims no total for a folder below them", () => {
  const map = patternMap(answer({
    outside: measure(100, 10_000),
    immediate_folders: [{ name: "001", subtree: measure(9, 900), pattern_confirmed: null }],
    rows: [row("{1}/reads/{2}.gz", 1, 500, 50_000, [field(1), field(2)]), row("{1}/aligned/{2}.bam", 2, 400, 40_000, [field(1, { max: "450" }), field(2, { same_as_field: 1 })])],
  }), false);

  expect(path(map.within)).toBe("<001 – 450>");
  expect(map.sections.map((section) => [text(section.name), section.folder, section.total, section.outside])).toEqual([["reads", undefined, undefined, undefined], ["aligned", undefined, undefined, undefined]]);
  expect(text(map.sections[1].folders[0].lines[0].name)).toBe("=.bam");
  expect(map.bare).toBeUndefined();
  expect(map.outside).toEqual({ files: 100, bytes: 10_000 });
});

it("never says a folder has no match where the one pattern's folder varies", () => {
  const map = patternMap(answer({
    outside: measure(2, 200),
    immediate_folders: [{ name: "day=001", subtree: measure(1, 100), pattern_confirmed: null }],
    rows: [row("day={1}/part-{2}.parquet", 1, 998, 99_800, [field(1), field(2)])],
  }), false);

  expect(map.bare).toBeUndefined();
  expect(map.within).toEqual([]);
  expect(map.sections).toHaveLength(1);
  expect(map.sections[0].name).toBeUndefined();
  expect(path(map.sections[0].folders[0].path)).toBe("day=<001 – 300>");
  expect(map.outside).toEqual({ files: 2, bytes: 200 });
});

it("draws the endings of one name as one line, without the ending in the name", () => {
  const map = patternMap(answer({ rows: [row("a/{1}.bam", 1, 300, 60_000, [field(1)]), row("a/{1}.bam.bai", 1, 300, 600, [field(1)])] }), false);
  const [line] = map.sections[0].folders[0].lines;

  expect(text(line.name)).toBe("<001 – 300>");
  expect(line.group.members.map((member) => member.suffix)).toEqual([".bam", ".bam.bai"]);
  expect(line.amount).toEqual({ files: 600, bytes: 60_600 });
});

it("orders an estimate by its shares and says nothing of what is outside", () => {
  const uncounted = { ...measure(0, 0), file_count: null, size_bytes: null };
  const map = patternMap(answer({
    abstained: null, outside: uncounted, estimate: { eligible_file_count: 1000, largest_file_count: 10, uniform_sample_size: 90, covered_file_share: 0.9 },
    immediate_folders: [{ name: "a", subtree: measure(300, 1), pattern_confirmed: null }, { name: "b", subtree: measure(700, 1), pattern_confirmed: null }],
    rows: [{ ...row("a/{1}", 1, 0, 0, [field(1)]), matched: uncounted, estimated_file_share: 0.25 }, { ...row("b/{1}", 2, 0, 0, [field(1)]), matched: uncounted, estimated_file_share: 0.65 }],
  }), false);

  expect(map.sections.map((section) => [section.folder, section.share, section.outside])).toEqual([["b", 0.65, undefined], ["a", 0.25, undefined]]);
  expect(map.outside).toBeUndefined();
});

it("labels a varying part by its values, its range, or a value and how many others", () => {
  const top = (...values: string[]) => values.map((value) => ({ value, file_count: 1 }));
  const code = { type: "short_code", min: "ACB", max: "YRI", distinct_more_than: null, range_status: null } as const;
  expect(partLabel(field(1, { ...code, distinct: 2, top_values: top("NA", "HG") }))).toEqual({ text: "HG | NA" });
  expect(partLabel(field(1))).toEqual({ text: "001 – 300" });
  expect(partLabel(field(1, { ...code, distinct: 26, top_values: top("GWD", "YRI") }))).toEqual({ text: "GWD", more: "+25" });
  expect(partLabel(field(1, { type: "categorical", min: "a", max: "z", top_values: top("works") }))).toEqual({ text: "works", more: "+256 or more" });
  expect(partLabel(field(1, { min: null, max: null, distinct_more_than: null }))).toEqual({ text: "number", more: undefined });
});
