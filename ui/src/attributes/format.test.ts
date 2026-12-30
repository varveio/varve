import { expect, it } from "vitest";
import { factLabel, formatAttribute, formatAttributeBound, formatDuration, headerSetting, naturalOp, parseAttributeBound } from "./format";

it("totals peaks and maxima by the greatest, sizes, durations and counts by the sum, shares by the average", () => {
  expect(naturalOp("task.peak-rss-bytes")).toBe("max");
  expect(naturalOp("task.cgroup-peak-bytes")).toBe("max");
  expect(naturalOp("job.min-free-bytes")).toBe("min");
  expect(naturalOp("data.input-bytes")).toBe("sum");
  expect(naturalOp("nextflow.duration-s")).toBe("sum");
  expect(naturalOp("nextflow.cpu-hours")).toBe("sum");
  expect(naturalOp("nextflow.tasks-failed")).toBe("sum");
  expect(naturalOp("task.cpu-pct")).toBe("avg");
  expect(naturalOp("task.exit-code")).toBeUndefined();
  expect(naturalOp("nextflow.work-dir")).toBeUndefined();
});

it("formats numbers by the key's suffix and keeps the exact value in the title", () => {
  expect(formatAttribute("task.peak-rss-bytes", 3372724224)).toMatchObject({ text: "3.1 GiB", title: "3,372,724,224 bytes", numeric: true });
  expect(formatAttribute("nextflow.duration-s", 24410).text).toBe("6h 46m");
  // A key that spells its unit out is read beside its value, so the value does not repeat it; a suffix that abbreviates it leaves it to the value.
  expect(formatAttribute("nextflow.cpu-hours", 124.8)).toMatchObject({ text: "124.8", title: "124.8 h" });
  expect(formatAttribute("task.wall-h", 2).text).toBe("2 h");
  expect(formatAttribute("task.cpu-pct", 57.14).text).toBe("57.1 %");
  expect(formatAttribute("task.exit-code", 143).text).toBe("143");
  expect(formatAttribute("nextflow.resumed", true).text).toBe("yes");
  expect(formatAttribute("k", null).text).toBe("—");
  expect(formatDuration(0.412)).toBe("412 ms");
  expect(formatDuration(2 * 86400 + 4 * 3600)).toBe("2d 4h");
});

it("links only web URLs out, and storage URLs and places only where the resolver puts them", () => {
  const resolver = { storageURL: (url: string) => url.startsWith("s3://bucket/") ? "/s/bucket/work/x/" : undefined, path: (value: string) => `/s/bucket/${value}` };

  expect(formatAttribute("module.url", "https://example.org/modules/align")).toMatchObject({ href: "https://example.org/modules/align", external: true, text: "example.org/modules/align" });
  expect(formatAttribute("x.url", "javascript:alert(1)").href).toBeUndefined();
  expect(formatAttribute("nextflow.work-dir", "s3://bucket/work/x", resolver)).toMatchObject({ href: "/s/bucket/work/x/", text: "work/x", title: "s3://bucket/work/x" });
  expect(formatAttribute("nextflow.work-dir", "s3://other/work/x", resolver).href).toBeUndefined();
  expect(formatAttribute("nextflow.results-folder", "sigma/results-1/", resolver).href).toBe("/s/bucket/sigma/results-1/");
  expect(formatAttribute("nextflow.results-folder", "../escape/", resolver).href).toBeUndefined();
  expect(formatAttribute("nextflow.run-name", "sigma/run", resolver).href).toBeUndefined();
});

it("leaves a value with a scheme Varve does not place as text, under any key", () => {
  const resolver = { storageURL: () => undefined, path: (value: string) => `/s/lake/${value}` };
  for (const [key, value] of [["x.s3a-path", "s3a://example-runs/run1/"], ["x.fileuri-path", "file:///var/log/spark/x.log"], ["x.hdfs-file", "hdfs://nn/logs/x.log"], ["x.archive-dir", "ftp://example.org/archive/"]]) {
    expect(formatAttribute(key, value, resolver)).toEqual({ text: value, title: undefined, numeric: false });
  }
});

it("reads the storage's header setting, and names a key by its whole leaf, unit suffix and all", () => {
  expect(headerSetting({ "ui.header-attributes": "[\"nextflow.run-name\",\"error.process\"]" })).toEqual(["nextflow.run-name", "error.process"]);
  expect(headerSetting({ "ui.header-attributes": "not json" })).toBeUndefined();
  expect(factLabel("nextflow.duration-s")).toBe("duration-s");
  expect(factLabel("survey.catalog-bytes")).toBe("catalog-bytes");
  expect(factLabel("nextflow.cpu-hours")).toBe("cpu-hours");
});

it("reads typed range ends by the key's suffix, and writes them back the same way", () => {
  expect(parseAttributeBound("task.realtime-s", "2h", true)).toEqual({ value: 7200 });
  expect(parseAttributeBound("task.realtime-s", "90", true)).toEqual({ value: 90 });
  expect(parseAttributeBound("task.realtime-s", "soon", true)).toEqual({ problem: "Use a duration such as 90s, 30m or 2h" });
  expect(parseAttributeBound("task.realtime-ms", "1.5s", true)).toEqual({ value: 1500 });
  expect(parseAttributeBound("nextflow.cpu-hours", "90m", true)).toEqual({ value: 1.5 });
  expect(parseAttributeBound("task.peak-rss-bytes", "10G", true)).toEqual({ value: 10737418240 });
  expect(parseAttributeBound("task.peak-rss-bytes", "9PiB", true)).toEqual({ value: 9 * 1024 ** 5 });
  expect(parseAttributeBound("task.peak-rss-bytes", "8EiB", true)).toEqual({ problem: "Too large: a size is under 8 EiB" });
  expect(parseAttributeBound("task.peak-rss-bytes", "lots", false)).toEqual({ problem: "Use a size such as 500MiB or 10GiB" });
  expect(parseAttributeBound("task.exit-code", "x", true)).toEqual({ problem: "Enter a number" });
  expect(parseAttributeBound("run.started", "2026-01-01", false)).toEqual({ value: "2026-01-01" });
  expect(formatAttributeBound("task.realtime-s", 5400)).toBe("1h30m");
  expect(formatAttributeBound("task.realtime-s", 0.5)).toBe("0.5");
  expect(formatAttributeBound("task.peak-rss-bytes", 10737418240)).toBe("10GiB");
  expect(formatAttributeBound("task.exit-code", 143)).toBe("143");
});

it("links a place key's value of one component, a folder at the storage's root, as it links a longer path", () => {
  const resolver = { path: (value: string) => `/s/bucket/${value}` };
  expect(formatAttribute("run.out-dir", "out", resolver).href).toBe("/s/bucket/out");
  // A value that is no path stays text: white space, a leading slash, a dot component.
  for (const value of ["two words", "/abs", "..", ""]) expect(formatAttribute("run.out-dir", value, resolver).href).toBeUndefined();
  // A key that names no place links nothing.
  expect(formatAttribute("run.name", "out", resolver).href).toBeUndefined();
});

it("reads a time or a day with no zone in the style of a zoned one, and says no zone", () => {
  expect(formatAttribute("run.started", "2026-12-09T14:40:57")).toMatchObject({ text: "9 Dec 2026, 14:40", title: "2026-12-09T14:40:57, with no time zone recorded" });
  expect(formatAttribute("run.started", "2026-12-09T14:40:57.250").text).toBe("9 Dec 2026, 14:40");
  expect(formatAttribute("run.day", "2026-12-09")).toMatchObject({ text: "9 Dec 2026", title: "2026-12-09" });
  // A zoned one keeps its zone's word; a day that is none stays as written.
  expect(formatAttribute("run.started", "2026-12-09T14:40:57Z").text).toBe("9 Dec 2026, 14:40 UTC");
  expect(formatAttribute("run.day", "2026-13-45").text).toBe("2026-13-45");
});

it("formats string arrays as comma-separated text without raw JSON or links, and accepts native arrays in headerSetting", () => {
  const resolver = { path: (value: string) => `/s/bucket/${value}` };
  expect(formatAttribute("data.format", ["bam", "fastq"])).toEqual({ text: "bam, fastq", title: undefined, numeric: false });
  expect(formatAttribute("data.format", ["bam"])).toEqual({ text: "bam", title: undefined, numeric: false });
  expect(formatAttribute("data.format", [])).toEqual({ text: "—", numeric: false });
  expect(formatAttribute("run.out-dir", ["https://example.org", "out/"], resolver)).toEqual({ text: "https://example.org, out/", title: undefined, numeric: false });

  const long = ["alpha-01234567890123456789", "beta-01234567890123456789", "gamma-01234567890123456789", "delta"];
  const joined = long.join(", ");
  expect(formatAttribute("data.samples", long)).toEqual({ text: joined, title: joined, numeric: false });
  expect(headerSetting({ "ui.header-attributes": ["nextflow.run-name", "error.process"] })).toEqual(["nextflow.run-name", "error.process"]);
});
