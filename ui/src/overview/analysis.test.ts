import { expect, it } from "vitest";
import { overviewParameters } from "./analysis";

/** queryOf is the `query` an Overview read sends under `filters`. */
function queryOf(filters: Parameters<typeof overviewParameters>[1]) {
  return overviewParameters(["types"], filters).get("query");
}

it("writes each tag filter as a condition, quoting a built-in key and a value the syntax reads", () => {
  expect(queryOf({ tags: [{ key: "project", value: "atlas" }] })).toBe("project:atlas");
  expect(queryOf({ tags: [{ key: "ext", value: "two words" }] })).toBe('"ext":"two words"');
  expect(queryOf({ tags: [{ key: "owner", value: "" }] })).toBe("-owner:*");
  expect(queryOf({ tags: [{ key: "a", value: "1" }, { key: "b", value: "2" }] })).toBe("a:1 b:2");
});

it("writes each size band as the range of file sizes it holds", () => {
  expect(["0 B", "<16 KiB", "16 KiB-1 MiB", "1-64 MiB", ">=64 MiB"].map((size) => queryOf({ tags: [], size }))).toEqual([
    "file_size:0",
    "file_size:>0 file_size:<16KiB",
    "file_size:>=16KiB file_size:<1MiB",
    "file_size:>=1MiB file_size:<64MiB",
    "file_size:>=64MiB",
  ]);
  expect(queryOf({ tags: [], size: "1 B" })).toBeNull();
});

it("writes a type as an extension, and an empty one as none", () => {
  expect(queryOf({ tags: [], type: "bam" })).toBe("ext:bam");
  expect(queryOf({ tags: [], type: "" })).toBe("-ext:*");
});

it("writes a modified range as its two half-open ends", () => {
  expect(queryOf({ tags: [], modifiedFrom: "2026-10-01T00:00:00Z" })).toBe("modified:>=2026-10-01T00:00:00Z");
  expect(queryOf({ tags: [], modifiedFrom: "2026-10-01T00:00:00Z", modifiedBefore: "2026-11-01T00:00:00+01:00" }))
    .toBe("modified:>=2026-10-01T00:00:00Z modified:<2026-11-01T00:00:00+01:00");
});

it("sends no query without filters, and the timeline unit only with parts", () => {
  expect(overviewParameters([], { tags: [], resolution: "day" }).toString()).toBe("");
  expect(overviewParameters(["timeline"], { tags: [], resolution: "day" }).toString()).toBe("include=timeline&resolution=day");
});
