import { expect, it } from "vitest";
import type { RecordRow } from "./model";
import { keyTotal, rowsCSV } from "./totals";

const figures = { count: 4, other_count: 0, sum: 10, min: 1, max: 4 };

it("totals a key by its natural operation", () => {
  expect(keyTotal("task.realtime-s", figures)).toEqual({ value: 10, count: 4, op: "sum" });
  expect(keyTotal("task.cpu-pct", figures)).toEqual({ value: 2.5, count: 4, op: "avg" });
  expect(keyTotal("task.peak-rss-bytes", figures)).toEqual({ value: 4, count: 4, op: "max" });
  expect(keyTotal("task.min-reads", figures)).toEqual({ value: 1, count: 4, op: "min" });
  expect(keyTotal("task.exit-code", figures).value).toBeNull();
  expect(keyTotal("task.realtime-s", { ...figures, count: 0, sum: null, min: null, max: null }).value).toBeNull();
});

it("writes the loaded rows as CSV with raw values, quoting and defusing untrusted text", () => {
  const row = {
    storageName: "bucket", storage_id: "bk_1", path: "a,b/", description: "=cmd \"x\"", kind: "prefix", registered_at: "2026-12-06T00:00:00Z",
    stats: { bytes: 2048, allocated_bytes: null, count: 3, modified_at: null }, exact: null,
    tags: { project: { value: "atlas", inherited_from: "" } }, attributes: { "task.realtime-s": 30, "data.formats": ["bam", "fastq"] },
  } as unknown as RecordRow;

  expect(rowsCSV([row], [{ kind: "tag", key: "project" }, { kind: "attribute", key: "task.realtime-s" }, { kind: "attribute", key: "data.formats" }, { kind: "attribute", key: "missing" }])).toBe(
    "storage,path,description,size_bytes,files,registered_at,project,task.realtime-s,data.formats,missing\r\n"
    + "bucket,\"a,b/\",\"'=cmd \"\"x\"\"\",2048,3,2026-12-06T00:00:00Z,atlas,30,\"bam, fastq\",\r\n");
});
