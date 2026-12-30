import { expect, it } from "vitest";
import { SIZE_BAND_TERMS, valueTerms } from "../record/query";
import { filterLinks, movedHref, periodLabel, timeValue } from "./filters";

/** queryOf is the Overview's query a link opens. */
function queryOf(href: string) {
  return new URL(href, "http://test").searchParams.get("o.q");
}

it("writes a panel's click into the query, in place of the field's own filters, keeping the rest of the address", () => {
  const links = filterLinks({ inventory: "inv_1", measure: "files", q: "@x:1", "o.q": "env:prod ext:tmp file_size:>0", "o.res": "day", view: "overview" }, "/s/archive/atlas/");
  const href = links.filter("ext", valueTerms("ext", "bam"));
  expect(queryOf(href)).toBe("env:prod ext:bam file_size:>0");
  expect(Object.fromEntries(new URL(href, "http://test").searchParams)).toMatchObject({ inventory: "inv_1", measure: "files", q: "@x:1", "o.res": "day", view: "overview" });
  expect(queryOf(links.filter("ext", valueTerms("ext", "")))).toBe("env:prod -ext:* file_size:>0");
  expect(queryOf(links.filter("env", valueTerms("env", "two words")))).toBe('env:"two words" ext:tmp file_size:>0');
  expect(queryOf(links.filter('"size"', valueTerms('"size"', "big")))).toBe('env:prod ext:tmp file_size:>0 "size":big');
  expect(queryOf(links.range("file_size", SIZE_BAND_TERMS["16_kib_to_1_mib"]))).toBe("env:prod ext:tmp file_size:>=16KiB file_size:<1MiB");
  expect(queryOf(links.range("modified", ["modified:>=2026-10-01", "modified:<2026-11-01"]))).toBe("env:prod ext:tmp file_size:>0 modified:>=2026-10-01 modified:<2026-11-01");
  expect(new URL(links.resolution("year"), "http://test").searchParams.get("o.res")).toBe("year");
  expect(new URL(links.resolution(undefined), "http://test").searchParams.has("o.res")).toBe(false);
});

it("names a period by its calendar name, or by its two ends where a calendar name would cover another", () => {
  expect(periodLabel("2026-10-01T00:00:00Z", "2026-11-01T00:00:00Z")).toBe("Oct 2026");
  expect(periodLabel("2026-11-03T10:00:00Z", "2026-11-03T11:00:00Z")).toBe("3 Nov 2026, 10:00 UTC");
  expect(periodLabel("2026-11-03T10:30:00Z", "2026-11-03T11:30:00Z")).toBe("3 Nov 2026, 10:30 UTC up to 3 Nov 2026, 11:30 UTC");
  // To the fraction of a second it is given, and a fraction under a millisecond keeps it off the hour.
  expect(periodLabel("2026-11-03T10:30:00.100Z", "2026-11-03T10:30:00.900000001Z")).toBe("3 Nov 2026, 10:30:00.1 UTC up to 3 Nov 2026, 10:30:00.900000001 UTC");
  expect(periodLabel("2026-11-03T10:00:00Z", "2026-11-03T11:00:00.0000001Z")).toBe("3 Nov 2026, 10:00 UTC up to 3 Nov 2026, 11:00:00.0000001 UTC");
});

it("narrows to a bar or a band beside the bounds typed, in place of an earlier click's range", () => {
  const range = (query: string, field: "modified" | "file_size", terms: string[]) => queryOf(filterLinks({ "o.q": query, view: "overview" }, "/s/archive/").range(field, terms));
  const q4 = ["modified:>=2025-10-01", "modified:<2026-01-01"];
  // A typed bound inside the bar stays, so the files are those of the bar it named.
  expect(range("modified:<2025-12-08", "modified", q4)).toBe("modified:<2025-12-08 modified:>=2025-10-01 modified:<2026-01-01");
  expect(range("file_size:>100MiB", "file_size", SIZE_BAND_TERMS["64_mib_and_over"])).toBe("file_size:>100MiB file_size:>=64MiB");
  // A bound the bar lies inside goes, an earlier bar's among them, where it was.
  expect(range("modified:>=2025-01-01 ext:bam modified:<2026-01-01", "modified", ["modified:>=2025-11-01", "modified:<2025-12-01"])).toBe("modified:>=2025-11-01 modified:<2025-12-01 ext:bam");
  expect(range("modified:>2025-09-30T23:59:59.999999999Z modified:<=2026-01-01T00:00:00Z", "modified", q4)).toBe("modified:>=2025-10-01 modified:<2026-01-01");
  expect(range("modified:>=2025-10-01T00:00:00.000000001Z", "modified", q4)).toBe("modified:>=2025-10-01T00:00:00.000000001Z modified:>=2025-10-01 modified:<2026-01-01");
  expect(range("file_size:>=1MiB file_size:<64MiB file_size:* -file_size:0", "file_size", SIZE_BAND_TERMS["1_mib_to_64_mib"])).toBe("file_size:>=1MiB file_size:<64MiB -file_size:0");
  expect(range("file_size:>0 file_size:<1GiB", "file_size", SIZE_BAND_TERMS.empty)).toBe("file_size:>0 file_size:0");
  expect(range("file_size:<1GB", "file_size", SIZE_BAND_TERMS.empty)).toBe("file_size:0");
  // A bound it cannot compare, a day or a time from now, stays.
  expect(range("modified:<now-90d modified:2025-11-03", "modified", q4)).toBe("modified:<now-90d modified:2025-11-03 modified:>=2025-10-01 modified:<2026-01-01");
  // A bound by a date never cuts its day: > starts after it and <= ends with it.
  expect(range("modified:>2025-10-01", "modified", q4)).toBe("modified:>2025-10-01 modified:>=2025-10-01 modified:<2026-01-01");
  expect(range("modified:<=2025-12-31", "modified", q4)).toBe("modified:>=2025-10-01 modified:<2026-01-01");
  // A range and a quoted size are read as the server reads them.
  expect(range("modified:2025-01-01..2025-12-31 ext:bam", "modified", q4)).toBe("modified:>=2025-10-01 modified:<2026-01-01 ext:bam");
  expect(range('file_size:>="1 MiB"', "file_size", SIZE_BAND_TERMS["64_mib_and_over"])).toBe("file_size:>=64MiB");
  // Nothing is after the last day, so a range is not inside it.
  expect(range("modified:>9999-12-31", "modified", q4)).toBe("modified:>9999-12-31 modified:>=2025-10-01 modified:<2026-01-01");
  // The older files keep a lower bound and lose an upper one past theirs.
  expect(range("modified:>=2020-01-01 modified:<2026-01-01", "modified", ["modified:<2024-01-01"])).toBe("modified:>=2020-01-01 modified:<2024-01-01");
});

it("writes a bar's UTC midnight as its date, and any other instant as given", () => {
  expect(timeValue("2025-10-01T00:00:00Z")).toBe("2025-10-01");
  expect(timeValue("2025-10-01T00:00:00.000000000Z")).toBe("2025-10-01");
  expect(timeValue("2025-10-01T13:00:00Z")).toBe("2025-10-01T13:00:00Z");
  expect(timeValue("2025-10-01T00:00:00.5Z")).toBe("2025-10-01T00:00:00.5Z");
});

it("moves a refused item a registered path has and a file has not to Registered paths' query, its tags as a tab does", () => {
  const moved = (query: string, at: number) => {
    const href = movedHref({ q: "area:results", "o.q": query, view: "overview" }, "/s/archive/", { start: at, end: at + 1, message: "" });
    return href === undefined ? undefined : Object.fromEntries(new URL(href, "http://test").searchParams);
  };
  expect(moved("ext:bam @cpu:>1 env:prod", 8)).toEqual({ view: "paths", q: "@cpu:>1 env:prod", "o.q": "ext:bam env:prod" });
  expect(moved("sigma ext:bam", 0)).toEqual({ view: "paths", q: "sigma", "o.q": "ext:bam" });
  expect(moved("ext:bam registered:>now-7d", 8)?.q).toBe("registered:>now-7d");
  expect(moved("direct:env:prod", 0)?.q).toBe("direct:env:prod");
  expect(moved("automatic:true", 0)?.q).toBe("automatic:true");
  expect(moved("registration_method:parent", 0)?.q).toBe("registration_method:parent");
  // A file's own field, or a fault past the end, has nowhere to go.
  expect(moved("ext:>b", 0)).toBeUndefined();
  expect(moved("ext:bam (", 9)).toBeUndefined();
});
