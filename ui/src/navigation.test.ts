import { defaultParseSearch } from "@tanstack/react-router";
import { pathSelector } from "./components/PathRowParts";
import { describe, expect, it } from "vitest";
import { filesState, bucketSuffix, machineHref, parseMachinePathname, overviewState, pathsState, parseBucketPathname, parseBucketSuffix, parseStoragePathname, parseRecordSearch, filesystemPathSuffix, legacyAddress, StoragePathURLParseError, recordHref, recordStorageIDs, resourceHref, withoutFilters, overviewFilters, tagsToOverview, tagsToPaths, uncarriedTerms } from "./navigation";

describe("raw path URL codec", () => {
  it.each([
    ["", ""],
    ["report.txt", "report.txt"],
    ["runs", "runs"],
    ["a b", "a%20b"],
    ["café", "caf%C3%A9"],
    ["what?#", "what%3F%23"],
    ["back\\slash", "back%5Cslash"],
    ["literal%2F", "literal%252F"],
  ])("round-trips %s", (prefix, suffix) => {
    expect(filesystemPathSuffix(prefix)).toBe(suffix);
    expect(parseStoragePathname(`/s/work/${suffix}`, "work")).toBe(prefix);
  });

  it.each(["%2F", "%2f", "a%2Fb", "%", "%G0", "%00", "a%00b"])("refuses %s, which normalization gives no meaning", (suffix) => {
    expect(() => parseStoragePathname(`/s/work/${suffix}`, "work")).toThrow(StoragePathURLParseError);
  });

  it.each([
    ["/s/work", ""],
    ["/s/work/", ""],
    ["/s/work/runs/", "runs"],
    ["/s/work/a//b", "a/b"],
    ["/s/work//a", "a"],
    ["/s/work/a/../b", "b"],
    ["/s/work/%2E/a/%2e%2e/b", "b"],
    ["/s/work/a%7E", "a~"],
  ])("normalizes the Filesystem address %s to the path %s", (pathname, prefix) => {
    expect(parseStoragePathname(pathname, "work")).toBe(prefix);
  });

  it("preserves literal Bucket path forms without using the router splat", () => {
    const prefix = "/a//./../literal%2F/café/[x]|^/";
    const suffix = ";/a/;/;./;../literal%252F/caf%C3%A9/[x]|%5E/";
    expect(bucketSuffix(prefix)).toBe(suffix);
    expect(parseBucketSuffix(suffix)).toBe(prefix);
    expect(parseBucketPathname(`/s/archive/${suffix}`, "archive")).toBe(prefix);
    expect(resourceHref("bucket", "archive", prefix, { view: "files" })).toBe(`/s/archive/${suffix}?view=files`);
  });

  it("leaves a bare URL without a view and reads Files' retired names as files", () => {
    expect(parseRecordSearch({}).view).toBeUndefined();
    expect(parseRecordSearch({ view: "paths" }).view).toBe("paths");
    expect(parseRecordSearch({ view: "overview" }).view).toBe("overview");
    for (const view of ["files", "contents", "registered"]) expect(parseRecordSearch({ view }).view).toBe("files");
    expect(parseRecordSearch({ view: "children" }).view).toBeUndefined();
    expect(resourceHref("filesystem", "work", "runs")).toBe("/s/work/runs");
    expect(resourceHref("filesystem", "work", "runs", { q: "kind:run", view: "files" })).toBe("/s/work/runs?view=files&q=kind%3Arun");
    expect(resourceHref("bucket", "archive", "runs/")).toBe("/s/archive/runs/");
  });

  it("reads the Overview's measure as files or nothing, keeps it on the Overview, and drops it elsewhere", () => {
    expect(parseRecordSearch({ measure: "files" }).measure).toBe("files");
    expect(parseRecordSearch({ measure: "bytes" }).measure).toBeUndefined();
    expect(recordHref(overviewState({ measure: "files", "o.q": "ext:bam", sort: "size" }), "/s/work")).toBe("/s/work?view=overview&o.q=ext%3Abam&measure=files");
    expect(recordHref(filesState({ measure: "files", view: "overview" }), "/s/work")).toBe("/s/work?view=files");
  });

  it("keeps the selected inventory in the location URL", () => {
    const search = parseRecordSearch({ inventory: "inv_ck000000041061050o3g", view: "files" });

    expect(search.inventory).toBe("inv_ck000000041061050o3g");
    expect(parseRecordSearch({ inventory: " " }).inventory).toBeUndefined();
    expect(recordHref(search, "/s/archive")).toBe("/s/archive?view=files&inventory=inv_ck000000041061050o3g");
  });

  it("keeps each view's own state while walking, and the others' parameters a tab carries back", () => {
    const search = parseRecordSearch({ "o.q": "ext:bam", q: "runs kind:run", sort: "-size", source: "live", view: "paths" });

    expect(filesState(search)).toEqual({ sort: "-size", view: "files" });
    expect(overviewState(search)).toEqual({ "o.q": "ext:bam", q: "runs kind:run", view: "overview" });
    expect(pathsState(search)).toMatchObject({ "o.q": "ext:bam", q: "runs kind:run", sort: "-size", view: "paths" });
    expect(pathsState(search).source).toBeUndefined();
    expect(parseRecordSearch({ source: "disk" }).source).toBeUndefined();
  });

  it("keeps the selected inventory through every view's own controls", () => {
    const search = parseRecordSearch({ inventory: "inv_1", "o.q": "ext:bam", sort: "-size", view: "files" });

    expect(filesState(search)).toMatchObject({ inventory: "inv_1" });
    expect(overviewState(search)).toMatchObject({ inventory: "inv_1" });
    expect(pathsState(search)).toMatchObject({ inventory: "inv_1" });
  });
});

/** reread is the search an address opens, read as the router reads it. */
function reread(href: string) {
  return parseRecordSearch(defaultParseSearch(href.includes("?") ? href.slice(href.indexOf("?")) : ""));
}

describe("record URL state", () => {
  it("round-trips every index parameter and ignores unknown values", () => {
    const state = {
      sort: "-size",
      storage: "fs_one,bk_two",
      q: "March project:varve,search -lifecycle:* registered:>=2026-08-30T09:15:00.000Z",
    };
    const href = recordHref(state);

    expect(reread(href)).toEqual({ ...state, path: undefined });
    expect(href).toContain("q=March+project%3Avarve%2Csearch+-lifecycle%3A*+registered%3A%3E%3D2026-08-30T09%3A15%3A00.000Z");
  });

  it("keeps a query the router would otherwise read as JSON", () => {
    for (const q of ["2024", "true", "\"exit code\"", "\"a\" b", "null", "[1]"]) expect(reread(recordHref({ q }, "/s/archive")).q).toBe(q);
    expect(parseRecordSearch(defaultParseSearch("?q=2024")).q).toBe("2024");
  });

  it("ignores retired presentation parameters from old URLs without crashing", () => {
    const legacy = parseRecordSearch({
      eph: "all",
      group: "tag:project",
      open: "none",
      rail: "1",
      sort: "-size",
      "t.project": "varve",
    });

    expect(legacy).toMatchObject({ sort: "-size", q: "project:varve" });
    expect(legacy).not.toHaveProperty("eph");
    // An old grouping spelling is not a `t:KEY` token, so it groups nothing.
    expect(legacy.group).toBeUndefined();
    expect(legacy).not.toHaveProperty("open");
    expect(legacy).not.toHaveProperty("rail");
    expect(recordHref(legacy)).toBe("/?sort=-size&q=project%3Avarve");
  });

  it("folds the old attribute conditions into the query, and leaves out where", () => {
    const search = parseRecordSearch(defaultParseSearch("?ahas=nextflow.latest-status&anot=error.message&a.task.exit-code=137%2C143&ar.task.realtime-s=60..3600&ar.cpu=..2&ar.mem=1..&where=size+%3E+1"));
    expect(search.q).toBe("@task.exit-code:137,143 @task.realtime-s:>=60 @task.realtime-s:<3600 @cpu:<2 @mem:>=1 @nextflow.latest-status:* -@error.message:*");
    expect(parseRecordSearch({ ...search, ahas: "nextflow.latest-status" }).q).toBe(search.q);
    expect(search).not.toHaveProperty("where");
  });

  it("clears every filter of Registered paths, and keeps what the list shows, the inventory it reads, and the Overview's own query", () => {
    const search = parseRecordSearch({ q: "env:prod", machine: "lab", cols: "t:env", sort: "-size", view: "paths", inventory: "inv_1", group: "t:env", measure: "files", row: "tool", "o.q": "ext:bam", "o.res": "day" });
    expect(withoutFilters(search)).toEqual({ cols: "t:env", sort: "-size", view: "paths", inventory: "inv_1", group: "t:env", measure: "files", row: "tool", "o.q": "ext:bam", "o.res": "day" });
  });

  it("keeps the value row's key while it is a key, and writes it back", () => {
    expect(parseRecordSearch({ row: "my-core.pipeline" }).row).toBe("my-core.pipeline");
    expect(parseRecordSearch({ row: 2024 }).row).toBe("2024");
    expect(parseRecordSearch({ row: "Not a key" }).row).toBeUndefined();
    expect(pathsState(parseRecordSearch({ row: "tool", view: "files" })).row).toBe("tool");
    expect(recordHref({ view: "paths", row: "tool" }, "/s/b/")).toBe("/s/b/?view=paths&row=tool");
  });

  it("keeps nest=1 through Registered paths, a cleared search and a pinned view, and drops it elsewhere", () => {
    const search = parseRecordSearch(defaultParseSearch("?view=paths&nest=1&q=area%3Aresults"));
    expect(search.nest).toBe(1);
    // The router may read again what it read; any other value is the list.
    expect(parseRecordSearch({ ...search }).nest).toBe(1);
    expect(parseRecordSearch({ nest: "1" }).nest).toBe(1);
    for (const other of ["0", "yes", 2, "", true]) expect(parseRecordSearch({ nest: other }).nest).toBeUndefined();
    expect(recordHref(search, "/s/b/")).toBe("/s/b/?view=paths&q=area%3Aresults&nest=1");
    expect(recordHref({ view: "paths" }, "/s/b/")).toBe("/s/b/?view=paths");
    expect(pathsState(search).nest).toBe(1);
    expect(withoutFilters(search)).toEqual({ nest: 1, view: "paths" });
    expect(filesState(search).nest).toBeUndefined();
    expect(overviewState(search).nest).toBeUndefined();
    // A view keeps its address, and opens through the same reader.
    expect(recordHref(parseRecordSearch(Object.fromEntries(new URLSearchParams(recordHref(search, "").slice(1)))), "/s/b/")).toBe("/s/b/?view=paths&q=area%3Aresults&nest=1");
  });

  it("adds a legacy filter to a query joined by OR in parentheses, once", () => {
    const search = parseRecordSearch({ q: "a:x OR b:y", "t.env": "prod" });
    expect(search.q).toBe("(a:x OR b:y) env:prod");
    expect(parseRecordSearch({ ...search, "t.env": "prod" }).q).toBe(search.q);
  });

  it("folds refresh states into one refresh term, in the query's order, and drops unknown words", () => {
    expect(parseRecordSearch({ refresh: ["partial,missing", "unrefreshed", "partial"] }).q).toBe("refresh:never,absent,truncated");
    expect(parseRecordSearch({ refresh: "full,future,partial" }).q).toBe("refresh:truncated,full");
    expect(parseRecordSearch({ refresh: "future" }).q).toBeUndefined();
  });

  it("folds direct tag values into direct terms", () => {
    // A literal comma or percent sign inside one value was escaped once more in the parameter.
    const search = reread("/?dt.project=50%25252C,plain,a%252Cb&dt.size=big+one");
    expect(search.q).toBe('direct:project:50%2C,plain,"a,b" direct:"size":"big one"');
  });

  it("reads only direct tag keys in the key grammar, so no other text goes into the query", () => {
    expect(parseRecordSearch({ "dt.__proto__": "x", "dt.a OR b": "y", "dt.env:prod -x": "z", "dt.constructor": "w" }).q).toBe("direct:constructor:w");
  });

  it("folds legacy filters in a fixed order, whatever order the address gives them", () => {
    const search = reread("/?dt.owner=dana&refresh=missing&t.env=prod&q=sigma");
    expect(search.q).toBe("sigma env:prod direct:owner:dana refresh:absent");
    expect(recordHref(search)).toBe("/?q=sigma+env%3Aprod+direct%3Aowner%3Adana+refresh%3Aabsent");
  });

  it.each(["-size", "files", "-refreshed", "my-core.pipeline", "-my-core.pipeline", "-@task.peak-rss-bytes", '"size"', "2024"])("round-trips the sort %s", (sort) => {
    const href = recordHref(reread(`/?sort=${encodeURIComponent(sort)}`));
    expect(reread(href).sort).toEqual(reread(`/?sort=${encodeURIComponent(sort)}`).sort);
    expect(legacyAddress(href.slice(1))).toBe(false);
  });

  it("says which addresses are in an earlier spelling", () => {
    for (const old of ["?t.env=prod", "?dt.env=prod", "?refresh=missing", "?ahas=x", "?size=1..", "?where=x", "?o.t.area=results", "?o.size=x", "?o.type=", "?o.from=x", "?o.before=x"]) expect(legacyAddress(old)).toBe(true);
    for (const now of ["?q=env%3Aprod", "?sort=-size", "?sort=size", "?o.q=ext%3Abam&o.res=day&view=overview", "?sort=size-desc"]) expect(legacyAddress(now)).toBe(false);
  });

  it("round-trips a canonical path only for one storage", () => {
    const state = parseRecordSearch({ storage: "fs_one", path: "runs/march", sort: "refreshed" });
    expect(state).toMatchObject({ storage: "fs_one", path: "runs/march", sort: "refreshed" });
    expect(recordStorageIDs(state)).toEqual(["fs_one"]);
    expect(parseRecordSearch(Object.fromEntries(new URL(recordHref(state), "https://varve.test").searchParams))).toEqual(state);
    expect(parseRecordSearch({ storage: "fs_one,fs_two", path: "runs" }).path).toBeUndefined();
  });

  it("falls back from malformed values and omits the default sort", () => {
    expect(parseRecordSearch({ group: "tag:", sort: "Largest", open: "yes", rail: true, q: " ", storage: 4 })).toEqual({
      path: undefined,
      q: undefined,
      sort: undefined,
      storage: undefined,
    });
    expect(parseRecordSearch({ sort: "path" }).sort).toBeUndefined();
  });

  it("keeps column keys the router would otherwise read as JSON", () => {
    for (const key of ["2024", "true", "1e3", "task.exit-code"]) expect(reread(recordHref({ cols: key }, "/s/archive")).cols).toBe(key);
  });
});

describe("legacy filter parameters", () => {
  // Links and pinned views made before the query carried these; each address is read through the fold.
  it.each([
    [{ "t.project": "varve,search" }, "project:varve,search"],
    [{ "t.color": "red%2Cblue,plain,50%252C" }, "color:\"red,blue\",plain,50%2C"],
    [{ "t.size": "big" }, "\"size\":big"],
    [{ "t.Bad": "x" }, undefined],
    [{ tag: "project", value: "varve" }, "project:varve"],
    [{ tag: "project", value: "old", "t.project": "new" }, "project:new"],
    [{ missing: "owner,lifecycle" }, "-owner:* -lifecycle:*"],
    [{ size: "10737418240.." }, "size:>=10GiB"],
    [{ size: "1500..1048576" }, "size:>=1500 size:<1MiB"],
    [{ size: "20..10" }, undefined],
    [{ size: "9007199254740993.." }, undefined],
    [{ registered: "7d" }, "registered:>=now-7d"],
    [{ registered: "24h" }, "registered:>=now-24h"],
    [{ refreshed: "within-24h" }, "refreshed:>=now-24h"],
    [{ modified: "older-90d" }, "modified:<now-90d"],
    [{ modified: "2026-01-01..2026-01-31" }, "modified:>=2026-01-01 modified:<=2026-01-31"],
    [{ refreshed: "..2026-08-26" }, "refreshed:<=2026-08-26"],
    [{ registered: "2026-02-30.." }, undefined],
    [{ registered: "1y" }, undefined],
    [{ since: "2026-08-30T11:15:00+02:00" }, "registered:>=2026-08-30T11:15:00+02:00"],
    [{ since: "2026-08-30T09:15:00Z", registered: "7d" }, "registered:>=2026-08-30T09:15:00Z"],
    [{ since: "2026-02-30T10:00:00Z" }, undefined],
    [{ q: "atlas runs", "t.kind": "run", missing: "owner" }, "atlas runs kind:run -owner:*"],
  ] as Array<[Record<string, unknown>, string | undefined]>)("folds %j into the query", (legacy, q) => {
    const search = parseRecordSearch(legacy);
    expect(search.q).toBe(q);
    expect(Object.keys(search).filter((name) => search[name as keyof typeof search] !== undefined && name !== "q")).toEqual([]);
  });

  it("writes the folded query back, so a saved view is rewritten when next saved", () => {
    const href = recordHref(parseRecordSearch({ view: "paths", "t.project": "varve", size: "1073741824..", modified: "older-30d" }), "/s/work");
    expect(href).toBe("/s/work?view=paths&q=project%3Avarve+size%3A%3E%3D1GiB+modified%3A%3Cnow-30d");
    expect(reread(href).q).toBe("project:varve size:>=1GiB modified:<now-30d");
  });
});

describe("the Overview's query in the URL", () => {
  it("keeps text the router would otherwise read as JSON", () => {
    for (const value of ["true", "1e3", "9007199254740993", "null", "kind:dataset", "\"quoted words\"", "2024"]) {
      const href = recordHref({ view: "overview", "o.q": value }, "/s/archive");
      expect(overviewFilters(reread(href)).query).toBe(value);
    }
  });

  it("round-trips a resolution and drops one that is not", () => {
    expect(overviewFilters(reread(recordHref({ "o.q": "ext:bam", "o.res": "month" }, "/s/archive")))).toEqual({ query: "ext:bam", resolution: "month" });
    expect(overviewFilters({ "o.res": "decade" })).toEqual({ query: "", resolution: undefined });
  });

  /** overviewQuery is the Overview's query an address with `parameters` opens. */
  const overviewQuery = (parameters: Record<string, string>) => reread(`/s/archive?${new URLSearchParams(parameters)}`)["o.q"];

  it("reads an earlier address's tag filters as tag terms, quoting a built-in key and a value the syntax reads", () => {
    expect(overviewQuery({ "o.t.area": "results" })).toBe("area:results");
    expect(overviewQuery({ "o.t.ext": "two words", "o.t.owner": "", "o.t.a": "1" })).toBe('a:1 "ext":"two words" -owner:*');
    expect(overviewQuery({ "o.t.kind": "true" })).toBe("kind:true");
    // A key outside the key grammar names no tag a query can say.
    expect(overviewQuery({ "o.t.a=b": "x" })).toBeUndefined();
  });

  it("reads an earlier address's size band, by its label or its key, as the range of file sizes it holds", () => {
    expect(["0 B", "<16 KiB", "16 KiB-1 MiB", "1-64 MiB", ">=64 MiB", "64_mib_and_over"].map((size) => overviewQuery({ "o.size": size }))).toEqual([
      "file_size:0",
      "file_size:>0 file_size:<16KiB",
      "file_size:>=16KiB file_size:<1MiB",
      "file_size:>=1MiB file_size:<64MiB",
      "file_size:>=64MiB",
      "file_size:>=64MiB",
    ]);
    expect(overviewQuery({ "o.size": "1 B" })).toBeUndefined();
  });

  it("reads an earlier address's type as an extension, and its time window as two half-open ends", () => {
    expect(overviewQuery({ "o.type": "bam" })).toBe("ext:bam");
    expect(overviewQuery({ "o.type": "" })).toBe("-ext:*");
    expect(overviewQuery({ "o.from": "2026-10-01T00:00:00Z", "o.before": "2026-11-01T00:00:00+01:00" })).toBe("modified:>=2026-10-01T00:00:00Z modified:<2026-11-01T00:00:00+01:00");
    expect(overviewQuery({ "o.from": "2026-10-01", "o.before": "x" })).toBeUndefined();
  });

  it("writes the earlier filters after the query, once, and the address anew without them", () => {
    const search = reread(`/s/archive?${new URLSearchParams({ view: "overview", "o.q": "area:results", "o.t.area": "results", "o.type": "bam", "o.res": "day" })}`);
    expect(search).toMatchObject({ "o.q": "area:results ext:bam", "o.res": "day" });
    expect(Object.keys(search).filter((name) => name.startsWith("o."))).toEqual(["o.res", "o.q"]);
    const href = recordHref(search, "/s/archive");
    expect(href).toBe("/s/archive?view=overview&o.q=area%3Aresults+ext%3Abam&o.res=day");
    expect(legacyAddress(href.slice(href.indexOf("?")))).toBe(false);
    // The router may read the address again with what it read merged in, and keep the earlier
    // parameters beside what it read; they are not written again.
    const merged = { ...parseRecordSearch({ ...search, "o.t.area": "results", "o.type": "bam" }), "o.t.area": "results", "o.type": "bam" };
    expect(merged["o.q"]).toBe("area:results ext:bam");
    expect(recordHref(merged, "/s/archive")).toBe(href);
    expect(recordHref(overviewState(merged), "/s/archive")).toBe("/s/archive?view=overview&o.q=area%3Aresults+ext%3Abam&o.res=day");
  });
});

describe("tag carry between Registered paths and the Overview", () => {
  it("carries every item of tag terms only, groups and negations among them, and leaves the rest behind", () => {
    const q = "area:results -owner:* project:a,b -lifecycle:keep @nextflow.cpu-hours:* \"size\":big direct:env:prod stage:* (env:a OR env:b) (env:a OR area:b) -(env:a area:b) (env:a OR direct:area:b) path:x sigma";
    expect(tagsToOverview({ q, "o.q": "ext:bam", view: "paths" })).toEqual({ q, "o.q": "ext:bam area:results -owner:* project:a,b -lifecycle:keep \"size\":big stage:* (env:a OR env:b) (env:a OR area:b) -(env:a area:b)", view: "paths" });
    expect(uncarriedTerms(q)).toEqual(["@nextflow.cpu-hours:*", "direct:env:prod", "(env:a OR direct:area:b)", "path:x", "sigma"]);
    // A top level joined by OR carries in parentheses, unless an item of it is not of tags.
    expect(tagsToOverview({ q: "area:a OR env:b", "o.q": "ext:bam" })).toEqual({ q: "area:a OR env:b", "o.q": "ext:bam (area:a OR env:b)" });
    expect(tagsToOverview({ q: "(area:a) OR (env:b -env:c)" })).toEqual({ q: "(area:a) OR (env:b -env:c)", "o.q": "((area:a) OR (env:b -env:c))" });
    expect(tagsToOverview({ q: "area:a OR @x:1" })).toEqual({ q: "area:a OR @x:1", "o.q": undefined });
    // From the Overview a negated value comes back, with the files' own terms left there.
    expect(tagsToPaths({ "o.q": "-nextflow.run-outcome:failed ext:bam" })).toEqual({ q: "-nextflow.run-outcome:failed", "o.q": "-nextflow.run-outcome:failed ext:bam" });
  });

  it("gives each query's tag terms way to the other's, keeping a term in both in its place", () => {
    expect(tagsToOverview({ q: "area:work", "o.q": "area:results ext:bam owner:x" })).toEqual({ q: "area:work", "o.q": "ext:bam area:work" });
    expect(tagsToPaths({ q: "area:results @x:*", "o.q": "area:work -owner:* file_size:0" })).toEqual({ q: "@x:* area:work -owner:*", "o.q": "area:work -owner:* file_size:0" });
    expect(tagsToPaths({ q: "@x:* area:results", "o.q": "ext:bam area:results" })).toEqual({ q: "@x:* area:results", "o.q": "ext:bam area:results" });
    expect(tagsToPaths({ q: "area:results", "o.q": "ext:bam", view: "overview" })).toEqual({ q: undefined, "o.q": "ext:bam", view: "overview" });
  });

  it("goes there and back unchanged", () => {
    for (const q of ["area:results", "area:results -owner:*", "-owner:* @x:>1", "env:a,b (env:c OR env:d) sigma", "-env:a (env:b OR area:c) direct:env:d"]) {
      const there = tagsToOverview({ q, "o.q": "ext:bam modified:<now-90d" });
      expect(tagsToPaths(there)).toEqual({ q, "o.q": there["o.q"] });
      expect(tagsToOverview(tagsToPaths(there))).toEqual(there);
    }
  });
});

describe("addresses on a machine", () => {
  const people = { machine: "devbox", path: "/people/alice" };

  it("links a Filesystem without an alias by its machine and absolute path", () => {
    expect(resourceHref("filesystem", people, "")).toBe("/s/devbox/people/alice");
    expect(resourceHref("filesystem", people, "projects/varve", { view: "files" })).toBe("/s/devbox/people/alice/projects/varve?view=files");
    expect(resourceHref("filesystem", { machine: "devbox", path: "/" }, "")).toBe("/s/devbox");
    expect(resourceHref("filesystem", { machine: "devbox", path: "/" }, "etc")).toBe("/s/devbox/etc");
    expect(machineHref("devbox")).toBe("/s/devbox");
  });

  it("copies a path on a machine in the CLI form, and other storage as HEAD:REST", () => {
    expect(pathSelector("filesystem", people, "projects", "fs_00000000000000000000")).toBe("devbox:/people/alice/projects");
    expect(pathSelector("filesystem", { machine: "devbox", path: "/" }, "", "fs_00000000000000000000")).toBe("devbox:/");
    expect(pathSelector("filesystem", "work", "runs", "fs_00000000000000000000")).toBe("work:runs");
    expect(pathSelector("bucket", "archive", "runs/", "bk_d6jc2u0fctc5g3p2m7hg")).toBe("archive:runs/");
    expect(pathSelector("bucket", "archive", "", "bk_d6jc2u0fctc5g3p2m7hg")).toBe("archive:");
    expect(pathSelector("bucket", "archive", "/x", "bk_d6jc2u0fctc5g3p2m7hg")).toBe("archive:/x");
    // After a slug, `archive://x` would be read as a URI; the Bucket's ID makes it `HEAD:REST`.
    expect(pathSelector("bucket", "archive", "//x", "bk_d6jc2u0fctc5g3p2m7hg")).toBe("bk_d6jc2u0fctc5g3p2m7hg://x");
  });

  it("percent-encodes each segment and reads a colon back from either spelling", () => {
    const drive = { machine: "pc", path: "/C:/" };
    const href = resourceHref("filesystem", drive, "data/a:b c");
    expect(href).toBe("/s/pc/C%3A/data/a%3Ab%20c");
    expect(parseMachinePathname(href, "pc")).toBe("/C:/data/a:b c");
    expect(parseMachinePathname("/s/pc/C:/data/a:b", "pc")).toBe("/C:/data/a:b");
    expect(pathSelector("filesystem", drive, "data", "fs_00000000000000000000")).toBe("pc:/C:/data");
  });

  it("reads the machine's address, with or without its slash, as its folder /", () => {
    expect(parseMachinePathname("/s/devbox", "devbox")).toBe("/");
    expect(parseMachinePathname("/s/devbox/", "devbox")).toBe("/");
  });

  it.each([
    ["/s/devbox/a//b", "/a/b"],
    ["/s/devbox//a", "/a"],
    ["/s/devbox/people/", "/people"],
    ["/s/devbox/%2E/a", "/a"],
    ["/s/devbox/a/%2e%2e/b", "/b"],
    ["/s/devbox/a/../b", "/b"],
    ["/s/devbox/./a", "/a"],
    ["/s/devbox/..", "/"],
  ])("normalizes %s to %s, as the browser and the router do", (pathname, path) => {
    expect(parseMachinePathname(pathname, "devbox")).toBe(path);
  });

  it.each(["/s/devbox/a%2Fb", "/s/devbox/%G0", "/s/devbox/%00", "/s/devbox/a/%00/b", "/s/other/a"])("rejects %s", (pathname) => {
    expect(() => parseMachinePathname(pathname, "devbox")).toThrow(StoragePathURLParseError);
  });
});
