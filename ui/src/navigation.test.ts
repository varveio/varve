import { pathSelector } from "./components/PathRowParts";
import { describe, expect, it } from "vitest";
import { filesState, bucketSuffix, machineHref, parseMachinePathname, overviewState, pathsState, parseBucketPathname, parseBucketSuffix, parseStoragePathname, parseRecordSearch, parseSearch, filesystemPathSuffix, StoragePathURLParseError, recordHref, recordStorageIDs, resourceHref, withoutFilters, overviewFilters, tagsToOverview, tagsToPaths, uncarriedTerms } from "./navigation";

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

  it("addresses a Filesystem folder written with a final slash without it", () => {
    expect(resourceHref("filesystem", "work", "some/folder/")).toBe("/s/work/some/folder");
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
    expect(resourceHref("bucket", "archive", prefix, { view: "files" })).toBe(`/s/archive/${suffix}?view=inside`);
  });

  it("leaves a bare URL without a view, reads inside and usage, and reads their retired names as the lens that took their place", () => {
    expect(parseRecordSearch({}).view).toBeUndefined();
    expect(parseRecordSearch({ view: "paths" }).view).toBe("paths");
    // An address spells Inside `inside` and Usage `usage`; the pages keep their earlier names for them.
    for (const view of ["usage", "overview"]) expect(parseRecordSearch({ view }).view).toBe("overview");
    for (const view of ["inside", "files", "contents", "registered"]) expect(parseRecordSearch({ view }).view).toBe("files");
    expect(parseRecordSearch({ view: "children" }).view).toBeUndefined();
    expect(resourceHref("filesystem", "work", "runs")).toBe("/s/work/runs");
    expect(resourceHref("filesystem", "work", "runs", { q: "kind:run", view: "files" })).toBe("/s/work/runs?view=inside&q=kind%3Arun");
    expect(resourceHref("bucket", "archive", "runs/")).toBe("/s/archive/runs/");
  });

  it("reads the Overview's measure as files or nothing, keeps it on the Overview, and drops it elsewhere", () => {
    expect(parseRecordSearch({ measure: "files" }).measure).toBe("files");
    expect(parseRecordSearch({ measure: "bytes" }).measure).toBeUndefined();
    expect(recordHref(overviewState({ measure: "files", "o.q": "ext:bam", sort: "size" }), "/s/work")).toBe("/s/work?view=overview&o.q=ext%3Abam&measure=files");
    expect(recordHref(filesState({ measure: "files", view: "overview" }), "/s/work")).toBe("/s/work?view=inside");
  });

  it("keeps the selected inventory in the location URL", () => {
    const search = parseRecordSearch({ inventory: "inv_ck000000041061050o3g", view: "files" });

    expect(search.inventory).toBe("inv_ck000000041061050o3g");
    expect(parseRecordSearch({ inventory: " " }).inventory).toBeUndefined();
    expect(recordHref(search, "/s/archive")).toBe("/s/archive?view=inside&inventory=inv_ck000000041061050o3g");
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
  return parseRecordSearch(parseSearch(href.includes("?") ? href.slice(href.indexOf("?")) : ""));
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

  it("keeps a query that would also read as JSON as its text, written plainly", () => {
    for (const q of ["2024", "true", "\"exit code\"", "\"a\" b", "null", "[1]"]) expect(reread(recordHref({ q }, "/s/archive")).q).toBe(q);
    expect(recordHref({ q: "2024" })).toBe("/?q=2024");
    expect(recordHref({ q: "\"exit code\"" })).toBe("/?q=%22exit+code%22");
    expect(reread("/?q=true").q).toBe("true");
  });

  it("ignores retired presentation parameters from old URLs without crashing", () => {
    const legacy = parseRecordSearch({
      eph: "all",
      group: "tag:project",
      open: "none",
      rail: "1",
      sort: "-size",
    });

    expect(legacy).toMatchObject({ sort: "-size" });
    expect(legacy).not.toHaveProperty("eph");
    // An old grouping spelling is not a `t:KEY` token, so it groups nothing.
    expect(legacy.group).toBeUndefined();
    expect(legacy).not.toHaveProperty("open");
    expect(legacy).not.toHaveProperty("rail");
    expect(recordHref(legacy)).toBe("/?sort=-size");
  });

  it("ignores the filter parameters of addresses from before the query", () => {
    const search = reread("/s/b/?view=overview&q=env%3Aprod&t.project=varve&dt.owner=dana&a.cpu=2&ar.mem=1..&ahas=x&anot=y&missing=owner&refresh=missing&size=1..&since=2026-08-30T09%3A15%3A00Z&modified=older-90d&where=x&o.t.area=results&o.size=x&o.type=bam&o.from=x&o.before=x");
    expect(Object.entries(search).filter(([, value]) => value !== undefined)).toEqual([["q", "env:prod"], ["view", "overview"]]);
    expect(recordHref(search, "/s/b/")).toBe("/s/b/?view=overview&q=env%3Aprod");
  });

  it("clears every filter of Registered paths, and keeps what the list shows, the inventory it reads, and the Overview's own query", () => {
    const search = parseRecordSearch({ q: "env:prod", machine: "lab", cols: "t:env", sort: "-size", view: "paths", inventory: "inv_1", group: "t:env", measure: "files", row: "tool", "o.q": "ext:bam", "o.res": "day" });
    expect(withoutFilters(search)).toEqual({ cols: "t:env", sort: "-size", view: "paths", inventory: "inv_1", group: "t:env", measure: "files", row: "tool", "o.q": "ext:bam", "o.res": "day" });
  });

  it("keeps the value row's key while it is a key, and writes it back", () => {
    expect(parseRecordSearch({ row: "my-core.pipeline" }).row).toBe("my-core.pipeline");
    expect(reread("/?row=2024").row).toBe("2024");
    expect(parseRecordSearch({ row: "Not a key" }).row).toBeUndefined();
    expect(pathsState(parseRecordSearch({ row: "tool", view: "files" })).row).toBe("tool");
    expect(recordHref({ view: "paths", row: "tool" }, "/s/b/")).toBe("/s/b/?view=paths&row=tool");
  });

  it("keeps nest=1 through Registered paths, a cleared search and a pinned view, and drops it elsewhere", () => {
    const search = reread("?view=paths&nest=1&q=area%3Aresults");
    expect(search.nest).toBe("1");
    // The router may read again what it read; any other value is the list.
    expect(parseRecordSearch({ ...search }).nest).toBe("1");
    for (const other of ["0", "yes", "2", "", "true"]) expect(parseRecordSearch({ nest: other }).nest).toBeUndefined();
    expect(recordHref(search, "/s/b/")).toBe("/s/b/?view=paths&q=area%3Aresults&nest=1");
    expect(recordHref({ view: "paths" }, "/s/b/")).toBe("/s/b/?view=paths");
    expect(pathsState(search).nest).toBe("1");
    expect(withoutFilters(search)).toEqual({ nest: "1", view: "paths" });
    expect(filesState(search).nest).toBeUndefined();
    expect(overviewState(search).nest).toBeUndefined();
    // A view keeps its address, and opens through the same reader.
    expect(recordHref(parseRecordSearch(Object.fromEntries(new URLSearchParams(recordHref(search, "").slice(1)))), "/s/b/")).toBe("/s/b/?view=paths&q=area%3Aresults&nest=1");
  });

  it.each(["-size", "files", "-refreshed", "my-core.pipeline", "-my-core.pipeline", "-@task.peak-rss-bytes", '"size"', "2024"])("round-trips the sort %s", (sort) => {
    const href = recordHref(reread(`/?sort=${encodeURIComponent(sort)}`));
    expect(reread(href).sort).toEqual(reread(`/?sort=${encodeURIComponent(sort)}`).sort);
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
    // The name ascending stays where it is written: on Inside it is not the order an address with none has.
    expect(parseRecordSearch({ sort: "path" }).sort).toBe("path");
    expect(parseRecordSearch({ sort: "-path" }).sort).toBe("-path");
  });

  it("keeps column keys that would also read as JSON as their text", () => {
    for (const key of ["2024", "true", "1e3", "task.exit-code"]) expect(reread(recordHref({ cols: key }, "/s/archive")).cols).toBe(key);
  });
});

describe("the Overview's query in the URL", () => {
  it("keeps text that would also read as JSON as its text", () => {
    for (const value of ["true", "1e3", "9007199254740993", "null", "kind:dataset", "\"quoted words\"", "2024"]) {
      const href = recordHref({ view: "overview", "o.q": value }, "/s/archive");
      expect(overviewFilters(reread(href)).query).toBe(value);
    }
  });

  it("round-trips a resolution and drops one that is not", () => {
    expect(overviewFilters(reread(recordHref({ "o.q": "ext:bam", "o.res": "month" }, "/s/archive")))).toEqual({ query: "ext:bam", resolution: "month" });
    expect(overviewFilters({ "o.res": "decade" })).toEqual({ query: "", resolution: undefined });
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
    expect(resourceHref("filesystem", people, "projects/varve", { view: "files" })).toBe("/s/devbox/people/alice/projects/varve?view=inside");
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
