import { expect, it } from "vitest";
import { archive, work } from "../test/v1";
import { directory, registered } from "../test/v1-record";
import { rowFields, type RecordRow } from "./model";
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
    "storage,path,description,size_bytes,allocated_bytes,unsized_files,unmeasured_entries,coverage,files,registered_at,project,task.realtime-s,data.formats,missing\r\n"
    + "bucket,\"a,b/\",\"'=cmd \"\"x\"\"\",2048,,,,,3,2026-12-06T00:00:00Z,atlas,30,\"bam, fastq\",\r\n");
});

it("writes each row's length and space on disk under the names of the command line's columns", () => {
  const folder = directory(1921508554, 3353);
  const file = { ...folder, kind: "file" as const, subtree: null };
  const rows = [
    registered(work, "lab", { observation: { ...folder, subtree: { ...folder.subtree!, allocated_bytes: 56176640 } } }),
    registered(work, "partial", { observation: { ...folder, coverage: "truncated", subtree: { ...folder.subtree!, file_count: 4, size_bytes: 77, allocated_bytes: 110592, unsized_files: 3, unmeasured_entries: 2 } } }),
    registered(archive, "runs/", { observation: { ...folder, kind: "prefix", subtree: { ...folder.subtree!, file_count: 310, size_bytes: 8246337208, allocated_bytes: null } } }),
    registered(work, "unsized.img", { observation: { ...file, entry: { size_bytes: null, allocated_bytes: 4096, last_modified_at: null } } }),
    registered(work, "empty.txt", { observation: { ...file, entry: { size_bytes: 0, allocated_bytes: 0, last_modified_at: null } } }),
    registered(work, "never"),
  ].map((path) => ({ ...rowFields(path), storageName: path.storage_id === work.id ? "work" : "archive" }) as RecordRow);

  expect(rowsCSV(rows, []).split("\r\n")).toEqual([
    "storage,path,description,size_bytes,allocated_bytes,unsized_files,unmeasured_entries,coverage,files,registered_at",
    "work,lab,,1921508554,56176640,0,0,full,3353,2026-11-18T10:02:11.482019334Z",
    "work,partial,,77,110592,3,2,truncated,4,2026-11-18T10:02:11.482019334Z",
    "archive,runs/,,8246337208,,0,0,full,310,2026-11-18T10:02:11.482019334Z",
    "work,unsized.img,,,4096,,,full,,2026-11-18T10:02:11.482019334Z",
    "work,empty.txt,,0,0,,,full,,2026-11-18T10:02:11.482019334Z",
    "work,never,,,,,,,,2026-11-18T10:02:11.482019334Z",
    "",
  ]);

  // A key column whose bare key would repeat a header is headed by its kind too.
  const keyed = { ...rowFields(registered(work, "atlas", { observation: folder, tags: { coverage: "wide", site: "lab-2" }, attributes: { coverage: 30, site: "north" } })), storageName: "work" } as RecordRow;
  expect(rowsCSV([keyed], [{ kind: "tag", key: "coverage" }, { kind: "attribute", key: "coverage" }, { kind: "tag", key: "site" }, { kind: "attribute", key: "site" }])).toBe(
    "storage,path,description,size_bytes,allocated_bytes,unsized_files,unmeasured_entries,coverage,files,registered_at,tag:coverage,attribute:coverage,site,attribute:site\r\n"
    + "work,atlas,,1921508554,1921508554,0,0,full,3353,2026-11-18T10:02:11.482019334Z,wide,30,lab-2,north\r\n");
});
