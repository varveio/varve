import { defaultParseSearch } from "@tanstack/react-router";
import { pathSelector } from "./components/PathRowParts";
import { describe, expect, it } from "vitest";
import { browseState, bucketSuffix, machineHref, parseMachinePathname, chosenView, rememberChosenView, overviewState, pathsState, parseBucketPathname, parseBucketSuffix, parseStoragePathname, parseRecordSearch, filesystemPathSuffix, StoragePathURLParseError, recordDirectTagFilters, recordHref, recordStorageIDs, recordTagFilters, resourceHref, withRecordDirectTags, withRecordTags, withRecordTagSource, overviewFilters } from "./navigation";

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
    expect(resourceHref("filesystem", "work", "runs", { "t.kind": "run", view: "browse" })).toBe("/s/work/runs?view=browse&t.kind=run");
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
    const search = parseRecordSearch({ "o.size": "<16 KiB", q: "runs", sort: "size-desc", source: "live", "t.kind": "run", view: "paths" });

    expect(browseState(search)).toEqual({ sort: "size-desc", view: "browse" });
    expect(overviewState(search)).toEqual({ "o.size": "<16 KiB", view: "overview" });
    expect(pathsState(search)).toMatchObject({ q: "runs", sort: "size-desc", "t.kind": "run", view: "paths" });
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

describe("record URL state", () => {
  it("round-trips every index parameter and ignores unknown values", () => {
    const state = {
      missing: "lifecycle",
      refresh: "unrefreshed,missing,partial",
      since: "2026-08-30T09:15:00.000Z",
      sort: "size-desc" as const,
      "t.project": "varve,search",
      "t.owner": "research",
      storage: "fs_one,bk_two",
      q: "March benchmark",
    };
    const href = recordHref(state);
    const parameters = Object.fromEntries(new URL(href, "https://varve.test").searchParams);

    expect(parseRecordSearch(parameters)).toEqual({ ...state, path: undefined });
    expect(recordTagFilters(state)).toEqual({ project: ["varve", "search"], owner: ["research"] });
    expect(href).toContain("missing=lifecycle");
    expect(href).toContain("refresh=unrefreshed%2Cmissing%2Cpartial");
    expect(href).toContain("since=2026-08-30T09%3A15%3A00.000Z");
    expect(href).toContain("t.project=varve%2Csearch");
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

    expect(legacy).toMatchObject({ sort: "size-desc", "t.project": "varve" });
    expect(legacy).not.toHaveProperty("eph");
    expect(legacy).not.toHaveProperty("group");
    expect(legacy).not.toHaveProperty("open");
    expect(legacy).not.toHaveProperty("rail");
    expect(recordHref(legacy)).toBe("/?sort=size-desc&t.project=varve");
  });

  it("canonicalizes refresh state and round-trips a valid since instant", () => {
    const state = parseRecordSearch({
      refresh: ["partial,missing", "unrefreshed", "partial"],
      since: "2026-08-30T11:15:00+02:00",
    });

    expect(state.refresh).toBe("unrefreshed,missing,partial");
    expect(state.since).toBe("2026-08-30T11:15:00+02:00");
    expect(parseRecordSearch(Object.fromEntries(new URL(recordHref(state), "https://varve.test").searchParams))).toEqual(state);
  });

  it("drops invalid refresh values and malformed since instants", () => {
    expect(parseRecordSearch({ refresh: "future,partial,missing,partial", since: "2026-02-30T10:00:00Z" })).toMatchObject({
      refresh: "missing,partial",
      since: undefined,
    });
    expect(parseRecordSearch({ refresh: "future", since: "2026-08-30" })).toMatchObject({ refresh: undefined, since: undefined });
    expect(recordHref({ refresh: "future", since: "soon" })).toBe("/");
  });

  it("round-trips registration windows and lets an explicit since cutoff win", () => {
    for (const registered of ["7d", "2026-08-01..2026-08-26", "2026-08-01..", "..2026-08-26"]) {
      const state = parseRecordSearch({ registered });
      expect(state.registered).toBe(registered);
      expect(parseRecordSearch(Object.fromEntries(new URL(recordHref(state), "https://varve.test").searchParams))).toEqual(state);
    }

    const both = parseRecordSearch({ registered: "7d", since: "2026-08-30T09:15:00Z" });
    expect(both).toMatchObject({ registered: undefined, since: "2026-08-30T09:15:00Z" });
    expect(recordHref({ registered: "7d", since: "2026-08-30T09:15:00Z" })).not.toContain("registered=");
  });

  it("keeps fully refreshed in the canonical refresh order", () => {
    expect(parseRecordSearch({ refresh: "full,partial,unrefreshed" }).refresh).toBe("unrefreshed,partial,full");
  });

  it("round-trips size ranges, refresh and modified windows, and the modified sort", () => {
    for (const search of [{ size: "1073741824.." }, { size: "..1048576" }, { size: "10..20" }, { refreshed: "older-30d" }, { refreshed: "2026-08-01..2026-08-26" }, { modified: "older-180d" }, { modified: "2026-01-01..2026-03-31" }, { sort: "modified-desc" as const }]) {
      const state = parseRecordSearch(search);
      expect(state).toMatchObject(search);
      expect(parseRecordSearch(Object.fromEntries(new URL(recordHref(state), "https://varve.test").searchParams))).toEqual(state);
    }
    for (const size of ["..", "20..10", "5..5", "-1..", "1G..", "12345678901234567..", "9007199254740993.."]) {
      expect(parseRecordSearch({ size }).size).toBeUndefined();
    }
    expect(parseRecordSearch({ refreshed: "7d" }).refreshed).toBeUndefined();
    expect(parseRecordSearch({ modified: "older-7d" }).modified).toBeUndefined();
  });

  it("opens links that use the earlier entries sort name", () => {
    expect(parseRecordSearch({ sort: "entries-desc" }).sort).toBe("files-desc");
    expect(recordHref(parseRecordSearch({ sort: "entries" }))).toBe("/?sort=files");
  });

  it("drops malformed registration windows", () => {
    for (const registered of ["1y", "..", "2026-02-30..", "2026-08-26..2026-08-01", "2026-8-1..", "2026-08-01"]) {
      expect(parseRecordSearch({ registered }).registered).toBeUndefined();
    }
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

  it("maps the legacy tag and value pair for one release", () => {
    expect(parseRecordSearch({ tag: "project", value: "varve" })).toMatchObject({ "t.project": "varve" });
    expect(parseRecordSearch({ tag: "project", value: "old", "t.project": "new" })).toMatchObject({ "t.project": "new" });
    expect(withRecordTags({ q: "catalog" }, { project: ["varve", "search"] })).toEqual({ q: "catalog", "t.project": "varve,search" });
  });

  it("keeps a literal comma or percent sign inside one tag value", () => {
    const tags = { color: ["red,blue", "plain", "50%2C"] };
    const search = parseRecordSearch(Object.fromEntries(new URLSearchParams(recordHref(withRecordTags({}, tags)).split("?")[1])));

    expect(recordTagFilters(search)).toEqual(tags);
  });

  it("round-trips independent effective and direct predicates for one key", () => {
    const search = withRecordDirectTags(withRecordTags({}, { project: ["red,blue"] }), { project: ["50%2C", "plain"] });
    const parsed = parseRecordSearch(Object.fromEntries(new URLSearchParams(recordHref(search).split("?")[1])));

    expect(recordTagFilters(parsed)).toEqual({ project: ["red,blue"] });
    expect(recordDirectTagFilters(parsed)).toEqual({ project: ["50%2C", "plain"] });
    expect(withRecordTags(parsed, {})).toHaveProperty("dt.project");
    expect(withRecordDirectTags(parsed, {})).toHaveProperty("t.project");
  });

  it("moves one key between effective and direct predicates", () => {
    const search = withRecordDirectTags(withRecordTags({ q: "runs" }, { project: ["alpha"], owner: ["ml"] }), { project: ["beta"] });

    const direct = withRecordTagSource(search, "project", true);
    expect(recordTagFilters(direct)).toEqual({ owner: ["ml"] });
    expect(recordDirectTagFilters(direct)).toEqual({ project: ["alpha", "beta"] });
    expect(direct.q).toBe("runs");

    const effective = withRecordTagSource(direct, "project", false);
    expect(recordTagFilters(effective)).toEqual({ owner: ["ml"], project: ["alpha", "beta"] });
    expect(recordDirectTagFilters(effective)).toEqual({});
    expect(withRecordTagSource(effective, "lifecycle", true)).toBe(effective);
  });

  it("keeps a __proto__ tag key as an ordinary predicate", () => {
    const parsed = parseRecordSearch({ "dt.__proto__": "x", "t.__proto__": "y" });

    expect(Object.keys(recordDirectTagFilters(parsed))).toEqual(["__proto__"]);
    expect(recordDirectTagFilters(parsed).__proto__).toEqual(["x"]);
    expect(Object.keys(recordTagFilters(parsed))).toEqual(["__proto__"]);
    expect(JSON.stringify({ direct_tags: { ...recordDirectTagFilters(parsed) } })).toBe('{"direct_tags":{"__proto__":["x"]}}');
  });

  it("falls back from malformed values and omits the default sort", () => {
    expect(parseRecordSearch({ group: "tag:", sort: "largest", open: "yes", rail: true, q: " ", storage: 4 })).toEqual({
      missing: undefined,
      path: undefined,
      q: undefined,
      refresh: undefined,
      since: undefined,
      sort: undefined,
      storage: undefined,
    });
    expect(recordHref({ sort: "path" })).toBe("/");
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
