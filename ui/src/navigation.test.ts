import { defaultParseSearch } from "@tanstack/react-router";
import { pathSelector } from "./components/PathRowParts";
import { describe, expect, it } from "vitest";
import { browseState, bucketSuffix, machineHref, parseMachinePathname, chosenView, rememberChosenView, overviewState, pathsState, parseBucketPathname, parseBucketSuffix, parseStoragePathname, parseRecordSearch, filesystemPathSuffix, StoragePathURLParseError, recordDirectTagFilters, recordHref, recordStorageIDs, resourceHref, withRecordDirectTags, withoutFilters, overviewFilters } from "./navigation";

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
    expect(resourceHref("bucket", "archive", prefix, { view: "browse" })).toBe(`/s/archive/${suffix}?view=browse`);
  });

  it("leaves a bare URL without a view and reads Browse's retired names as browse", () => {
    expect(parseRecordSearch({}).view).toBeUndefined();
    expect(parseRecordSearch({ view: "paths" }).view).toBe("paths");
    expect(parseRecordSearch({ view: "overview" }).view).toBe("overview");
    expect(parseRecordSearch({ view: "contents" }).view).toBe("browse");
    expect(parseRecordSearch({ view: "browse" }).view).toBe("browse");
    expect(parseRecordSearch({ view: "registered" }).view).toBe("browse");
    expect(parseRecordSearch({ view: "children" }).view).toBeUndefined();
    expect(resourceHref("filesystem", "work", "runs")).toBe("/s/work/runs");
    expect(resourceHref("filesystem", "work", "runs", { q: "kind:run", view: "browse" })).toBe("/s/work/runs?view=browse&q=kind%3Arun");
    expect(resourceHref("bucket", "archive", "runs/")).toBe("/s/archive/runs/");
  });

  it("reads the Overview's measure as files or nothing, keeps it on the Overview, and drops it elsewhere", () => {
    expect(parseRecordSearch({ measure: "files" }).measure).toBe("files");
    expect(parseRecordSearch({ measure: "bytes" }).measure).toBeUndefined();
    expect(recordHref(overviewState({ measure: "files", "o.size": "0 B", sort: "size" }), "/s/work")).toBe("/s/work?view=overview&o.size=0+B&measure=files");
    expect(recordHref(browseState({ measure: "files", view: "overview" }), "/s/work")).toBe("/s/work?view=browse");
  });

  it("keeps the selected inventory in the location URL", () => {
    const search = parseRecordSearch({ inventory: "inv_ck000000041061050o3g", view: "browse" });

    expect(search.inventory).toBe("inv_ck000000041061050o3g");
    expect(parseRecordSearch({ inventory: " " }).inventory).toBeUndefined();
    expect(recordHref(search, "/s/archive")).toBe("/s/archive?view=browse&inventory=inv_ck000000041061050o3g");
  });

  it("remembers a chosen view for its storage and as the latest choice anywhere", () => {
    window.localStorage.clear();
    expect(chosenView("fs_a")).toBeUndefined();

    rememberChosenView("fs_a", "paths");
    rememberChosenView("fs_b", "overview");

    expect(chosenView("fs_a")).toBe("paths");
    expect(chosenView("fs_b")).toBe("overview");
    // A storage with no choice of its own follows the latest one.
    expect(chosenView("fs_c")).toBe("overview");
  });

  it("keeps each view's own state while walking and nothing of another view's", () => {
    const search = parseRecordSearch({ "o.size": "<16 KiB", q: "runs kind:run", sort: "size-desc", source: "live", view: "paths" });

    expect(browseState(search)).toEqual({ sort: "size-desc", view: "browse" });
    expect(overviewState(search)).toEqual({ "o.size": "<16 KiB", view: "overview" });
    expect(pathsState(search)).toMatchObject({ q: "runs kind:run", sort: "size-desc", view: "paths" });
    expect(pathsState(search)).not.toHaveProperty("source");
    expect(pathsState(search)).not.toHaveProperty("o.size");
    expect(parseRecordSearch({ source: "disk" }).source).toBeUndefined();
  });

  it("keeps the selected inventory through every view's own controls", () => {
    const search = parseRecordSearch({ inventory: "inv_1", "o.size": "<16 KiB", sort: "size-desc", view: "browse" });

    expect(browseState(search)).toMatchObject({ inventory: "inv_1" });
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
      refresh: "unrefreshed,missing,partial",
      sort: "size-desc" as const,
      "dt.project": "varve,search",
      storage: "fs_one,bk_two",
      q: "March project:varve,search -lifecycle:* registered:>=2026-08-30T09:15:00.000Z",
    };
    const href = recordHref(state);

    expect(reread(href)).toEqual({ ...state, path: undefined });
    expect(href).toContain("refresh=unrefreshed%2Cmissing%2Cpartial");
    expect(href).toContain("dt.project=varve%2Csearch");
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
      sort: "size-desc",
      "t.project": "varve",
    });

    expect(legacy).toMatchObject({ sort: "size-desc", q: "project:varve" });
    expect(legacy).not.toHaveProperty("eph");
    // An old grouping spelling is not a `t:KEY` token, so it groups nothing.
    expect(legacy.group).toBeUndefined();
    expect(legacy).not.toHaveProperty("open");
    expect(legacy).not.toHaveProperty("rail");
    expect(recordHref(legacy)).toBe("/?sort=size-desc&q=project%3Avarve");
  });

  it("folds the old attribute conditions into the query, and leaves out where", () => {
    const search = parseRecordSearch(defaultParseSearch("?ahas=nextflow.latest-status&anot=error.message&a.task.exit-code=137%2C143&ar.task.realtime-s=60..3600&ar.cpu=..2&ar.mem=1..&where=size+%3E+1"));
    expect(search.q).toBe("@task.exit-code:137,143 @task.realtime-s:>=60 @task.realtime-s:<3600 @cpu:<2 @mem:>=1 @nextflow.latest-status:* -@error.message:*");
    expect(parseRecordSearch({ ...search, ahas: "nextflow.latest-status" }).q).toBe(search.q);
    expect(search).not.toHaveProperty("where");
  });

  it("clears every filter, and keeps what the list shows and the inventory it reads", () => {
    const search = parseRecordSearch({ q: "env:prod", machine: "lab", refresh: "partial", "dt.owner": "ana", cols: "t:env", sort: "size-desc", view: "paths", inventory: "inv_1", group: "t:env", measure: "files" });
    expect(withoutFilters(search)).toEqual({ cols: "t:env", sort: "size-desc", view: "paths", inventory: "inv_1", group: "t:env", measure: "files" });
  });

  it("adds a legacy filter to a query joined by OR in parentheses, once", () => {
    const search = parseRecordSearch({ q: "a:x OR b:y", "t.env": "prod" });
    expect(search.q).toBe("(a:x OR b:y) env:prod");
    expect(parseRecordSearch({ ...search, "t.env": "prod" }).q).toBe(search.q);
  });

  it("canonicalizes refresh state", () => {
    expect(parseRecordSearch({ refresh: ["partial,missing", "unrefreshed", "partial"] }).refresh).toBe("unrefreshed,missing,partial");
    expect(parseRecordSearch({ refresh: "future,partial,missing,partial" }).refresh).toBe("missing,partial");
    expect(parseRecordSearch({ refresh: "future" }).refresh).toBeUndefined();
    expect(recordHref({ refresh: "future" })).toBe("/");
  });

  it("keeps fully refreshed in the canonical refresh order", () => {
    expect(parseRecordSearch({ refresh: "full,partial,unrefreshed" }).refresh).toBe("unrefreshed,partial,full");
  });

  it("opens links that use the earlier entries sort name", () => {
    expect(parseRecordSearch({ sort: "entries-desc" }).sort).toBe("files-desc");
    expect(recordHref(parseRecordSearch({ sort: "entries" }))).toBe("/?sort=files");
  });

  it("round-trips a canonical path only for one storage", () => {
    const state = parseRecordSearch({ storage: "fs_one", path: "runs/march", sort: "observed" });
    expect(state).toMatchObject({ storage: "fs_one", path: "runs/march", sort: "observed" });
    expect(recordStorageIDs(state)).toEqual(["fs_one"]);
    expect(parseRecordSearch(Object.fromEntries(new URL(recordHref(state), "https://varve.test").searchParams))).toEqual(state);
    expect(parseRecordSearch({ storage: "fs_one,fs_two", path: "runs" }).path).toBeUndefined();
  });

  it.each(["files", "files-desc", "registered", "registered-desc"] as const)("round-trips the %s record sort", (sort) => {
    const state = parseRecordSearch({ sort });
    expect(state.sort).toBe(sort);
    expect(parseRecordSearch(Object.fromEntries(new URL(recordHref(state), "https://varve.test").searchParams)).sort).toBe(sort);
  });

  it("round-trips direct predicates, a literal comma or percent sign kept inside one value", () => {
    const search = withRecordDirectTags({ q: "project:\"red,blue\"" }, { project: ["50%2C", "plain", "a,b"] });
    const parsed = parseRecordSearch(Object.fromEntries(new URLSearchParams(recordHref(search).split("?")[1])));

    expect(parsed.q).toBe("project:\"red,blue\"");
    expect(recordDirectTagFilters(parsed)).toEqual({ project: ["50%2C", "plain", "a,b"] });
    expect(withRecordDirectTags(parsed, {})).toEqual({ q: "project:\"red,blue\"" });
  });

  it("reads only direct predicates whose key is a key, so no other text goes into the query", () => {
    const parsed = parseRecordSearch({ "dt.__proto__": "x", "dt.a OR b": "y", "dt.env:prod -x": "z", "dt.constructor": "w" });

    expect(recordDirectTagFilters(parsed)).toEqual({ constructor: ["w"] });
    expect(Object.getPrototypeOf(recordDirectTagFilters(parsed))).toBeNull();
  });

  it("falls back from malformed values and omits the default sort", () => {
    expect(parseRecordSearch({ group: "tag:", sort: "largest", open: "yes", rail: true, q: " ", storage: 4 })).toEqual({
      path: undefined,
      q: undefined,
      refresh: undefined,
      sort: undefined,
      storage: undefined,
    });
    expect(recordHref({ sort: "path" })).toBe("/");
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

describe("overview filter URLs", () => {
  it("keeps text the router would otherwise read as JSON", () => {
    for (const value of ["true", "1e3", "9007199254740993", "null", "dataset", "", "\"quoted\"", ">=64 MiB"]) {
      const href = recordHref({ view: "overview", "o.t.kind": value }, "/s/archive");
      const parsed = parseRecordSearch(defaultParseSearch(href.slice(href.indexOf("?"))));

      expect(overviewFilters(parsed).tags).toEqual([{ key: "kind", value }]);
    }
  });

  it("round-trips a date range and resolution and drops values that are not one", () => {
    const href = recordHref({ "o.before": "2026-11-01T00:00:00Z", "o.from": "2026-10-01T00:00:00Z", "o.res": "month" }, "/s/archive");
    const filters = overviewFilters(parseRecordSearch(defaultParseSearch(href.slice(href.indexOf("?")))));

    expect([filters.modifiedFrom, filters.modifiedBefore, filters.resolution]).toEqual(["2026-10-01T00:00:00Z", "2026-11-01T00:00:00Z", "month"]);
    expect(overviewFilters({ "o.before": "2026-11-01", "o.from": "x", "o.res": "decade" })).toMatchObject({ modifiedBefore: undefined, modifiedFrom: undefined, resolution: undefined });
  });
});

describe("addresses on a machine", () => {
  const people = { machine: "devbox", path: "/people/alice" };

  it("links a Filesystem without an alias by its machine and absolute path", () => {
    expect(resourceHref("filesystem", people, "")).toBe("/s/devbox/people/alice");
    expect(resourceHref("filesystem", people, "projects/varve", { view: "browse" })).toBe("/s/devbox/people/alice/projects/varve?view=browse");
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
