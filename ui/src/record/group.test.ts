import { expect, it } from "vitest";
import { parseRecordSearch, recordHref } from "../navigation";
import { drilled, groupQuery, grouping, measureText, measureTitle, measureValue, parseMeasure } from "./group";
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
  expect(groupQuery(filters, { rows: "p", columns: "a", measure: { kind: "attribute", key: "x.hours", op: "avg" } })).toEqual({
    filter: { storage_ids: ["bk_1"] }, include: ["groups", "summary"], group_by: ["p", "a"], group_columns: "a",
    group_figures: "record", group_sort: "paths", group_limit: 1000, group_attributes: ["x.hours"],
  });
  expect(groupQuery(filters, { rows: "p", measure: { kind: "size" } })).toMatchObject({ group_by: ["p"], group_figures: "all", group_sort: "size" });
  expect(groupQuery({ storageIDs: [] }, { rows: "p", measure: { kind: "paths" } })).toBeNull();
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
