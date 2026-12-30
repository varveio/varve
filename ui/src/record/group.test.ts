import { describe, expect, it } from "vitest";
import { parseRecordSearch, recordHref } from "../navigation";
import { drilled, type GroupedState, type GroupedView, groupBasis, groupedView, groupQuery, grouping, measureLabel, measureText, measureTitle, measureValue, parseMeasure } from "./group";
import type { PathGroupValue } from "./model";

it("reads the Group state from the URL and writes it back", () => {
  const search = parseRecordSearch({ view: "paths", group: "t:my-core.pipeline", across: "t:area", measure: "a:nextflow.cpu-hours:sum" });
  expect(grouping(search, true)).toEqual({ rows: "my-core.pipeline", columns: "area", measure: { kind: "attribute", key: "nextflow.cpu-hours", op: "sum" } });
  expect(recordHref(search, "/s/b/")).toBe("/s/b/?view=paths&measure=a%3Anextflow.cpu-hours%3Asum&group=t%3Amy-core.pipeline&across=t%3Aarea");
  // Attribute keys are not row keys yet, columns need rows, and an unknown measure falls back by the storage.
  expect(parseRecordSearch({ group: "a:x", across: "t:y", measure: "a:x:median" })).toMatchObject({ group: undefined, across: undefined, measure: undefined });
  expect(grouping(parseRecordSearch({ group: "t:k" }), true)?.measure).toEqual({ kind: "size" });
  expect(grouping(parseRecordSearch({ group: "t:k" }), false)?.measure).toEqual({ kind: "paths" });
  expect(parseMeasure("files")).toEqual({ kind: "files" });
});

it("asks a record measure of the record alone, and a storage measure of the inventory", () => {
  const filters = { storageIDs: ["bk_1"] };
  expect(groupQuery(filters, { rows: "p", columns: "a", measure: { kind: "attribute", key: "x.hours", op: "avg" } }, "logical")).toEqual({
    filter: { storage_ids: ["bk_1"] }, include: ["groups", "summary"], group_by: ["p", "a"], group_columns: "a",
    group_figures: "record", group_sort: "paths", group_limit: 1000, group_attributes: ["x.hours"],
  });
  expect(groupQuery(filters, { rows: "p", measure: { kind: "size" } }, "logical")).toMatchObject({ group_by: ["p"], group_figures: "all", group_sort: "size" });
  expect(groupQuery({ storageIDs: [] }, { rows: "p", measure: { kind: "paths" } }, "logical")).toBeNull();
});

it.each([
  ["allocated", "On disk", "allocated", "size"],
  ["logical", "Size", "length", "size"],
  // Over both a list shows each path's own size; a table can only add up the length, and says so.
  [undefined, "Apparent size", "length", "file_size"],
] as const)("names the size a table of %s sizes adds up", (listBasis, label, basis, sort) => {
  const size = { kind: "size" } as const;
  expect(measureLabel(size, listBasis)).toBe(label);
  expect(groupBasis(listBasis)).toBe(basis);
  expect(groupQuery({ storageIDs: ["bk_1"] }, { rows: "p", measure: size }, listBasis)?.group_sort).toBe(sort);
});

it("shows unknown figures as a dash and lower bounds with ≥", () => {
  const value = { value: "a", path_count: 3, size_bytes: 2048, allocated_bytes: null, file_count: null, truncated_count: 1, cost_unknown_count: 0, estimated_storage_cost: null,
    attributes: { "x.hours": { count: 2, other_count: 1, sum: 5, min: 1, max: 4 }, "y.s": { count: 0, other_count: 0, sum: null, min: null, max: null } } } as unknown as PathGroupValue;
  expect(measureText(value, { kind: "size" }, "length")).toBe("≥2.0 KiB");
  expect(measureText(value, { kind: "files" }, "length")).toBe("—");
  expect(measureValue(value, { kind: "attribute", key: "x.hours", op: "avg" }, "length")).toBe(2.5);
  expect(measureText(value, { kind: "attribute", key: "y.s", op: "sum" }, "length")).toBe("—");
  const many = { ...value, path_count: 2500, attributes: { "x.hours": { count: 1437, other_count: 1063, sum: 5, min: 1, max: 4 } } } as unknown as PathGroupValue;
  expect(measureTitle(many, { kind: "attribute", key: "x.hours", op: "sum" })).toBe("2,500 paths; 1,437 with a number for x.hours, 1,063 with text");
});

it("drills into the list of a row or a cell, the null value as a missing tag", () => {
  const search = parseRecordSearch({ view: "paths", group: "t:p", across: "t:a", q: "runs p:x,y a:z", measure: "paths" });
  expect(drilled(search, [["p", "x"], ["a", null]])).toMatchObject({ q: "runs p:x -a:*", group: undefined, across: undefined });
  expect(drilled(parseRecordSearch({ q: "-p:*" }), [["p", "has space"], ["size", "big"]])).toMatchObject({ q: "p:\"has space\" \"size\":big" });
});

describe("groupedView", () => {
  // Every state a grouped page can be in, by the first rule that decides it.
  const states = [0, 1].flatMap((unreadable) => [0, 1].flatMap((listsFailed) => [0, 1].flatMap((failed) => [0, 1].flatMap((reading) => [0, 1].map((hasGroups) => (
    { unreadable: Boolean(unreadable), listsFailed: Boolean(listsFailed), failed: Boolean(failed), reading: Boolean(reading), hasGroups: Boolean(hasGroups) }
  ))))));

  it.each([
    ["a search that cannot be read", { unreadable: true }, "unreadable"],
    ["a storage list that failed", { unreadable: false, listsFailed: true }, "error"],
    ["a read that failed", { unreadable: false, listsFailed: false, failed: true }, "error"],
    ["an answer with values, read or being read again", { unreadable: false, listsFailed: false, failed: false, hasGroups: true }, "table"],
    ["no values while a list or the read is in flight", { unreadable: false, listsFailed: false, failed: false, hasGroups: false, reading: true }, "loading"],
    ["no values once the read has settled", { unreadable: false, listsFailed: false, failed: false, hasGroups: false, reading: false }, "empty"],
  ] as Array<[string, Partial<GroupedState>, GroupedView]>)("shows %s as one view", (_name, fixed, view) => {
    const matching = states.filter((state) => Object.entries(fixed).every(([name, value]) => state[name as keyof GroupedState] === value));
    expect(matching.length).toBeGreaterThan(0);
    for (const state of matching) expect(groupedView(state)).toBe(view);
  });

  it("gives every state a view, and placeholder rows only while something is read", () => {
    expect(states).toHaveLength(32);
    for (const state of states) {
      const view = groupedView(state);
      expect(["loading", "unreadable", "error", "empty", "table"]).toContain(view);
      if (view === "loading") expect(state.reading).toBe(true);
      if (view === "empty") expect(state.reading).toBe(false);
    }
  });
});
