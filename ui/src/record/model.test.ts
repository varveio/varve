import { describe, expect, it, vi } from "vitest";
import type { Path } from "../api/v1/paths";
import { MAX_GET_ADDRESS, queryPaths, setGetAddressLimitForTest } from "../api/v1/query";
import { activeRecordFilterCount, modifiedPresetChoices, pathFilter, refreshedPresetChoices, registeredPresetChoices, recordPathQuery, rowFields, rowModifiedAt, sortRows, tagGroupQuery, type RecordFilters, type RecordRow, type RowFields } from "./model";

describe("modified time", () => {
  const exact = { bytes: 1, modified_at: "2026-09-01T00:00:00Z" };
  const stats = { bytes: 1, count: 1, modified_at: "2026-08-01T00:00:00Z" };

  // The same kind rule as the server's modified_at sort and filter.
  it("uses inclusive stats for a navigable row and exact facts for a file or object", () => {
    expect(rowModifiedAt({ kind: "directory", stats })).toBe(stats.modified_at);
    expect(rowModifiedAt({ kind: "object_and_prefix", exact, stats })).toBe(stats.modified_at);
    expect(rowModifiedAt({ kind: "object", exact })).toBe(exact.modified_at);
    expect(rowModifiedAt({ kind: "absent" })).toBeNull();
    expect(rowModifiedAt({ kind: null, stats })).toBeNull();
    expect(rowModifiedAt({ kind: "directory", stats: { ...stats, modified_at: null } })).toBeNull();
  });

  it("sorts unknown times last in both directions", () => {
    const record = (path: string, fields: Partial<RowFields>) => ({ path, selectorRef: "work", storageName: "work", storageRef: "work", ...fields }) as RecordRow;
    const rows = [
      record("unknown", { kind: null }),
      record("old", { kind: "directory", stats }),
      record("new", { kind: "file", exact }),
    ];

    expect(sortRows(rows, { field: "modified", dir: "asc" }).map((row) => row.path)).toEqual(["old", "new", "unknown"]);
    expect(sortRows(rows, { field: "modified", dir: "desc" }).map((row) => row.path)).toEqual(["new", "old", "unknown"]);
  });
});

it("counts each item of the query, and not the Overview's filters", () => {
  expect(activeRecordFilterCount({ q: "project:alpha sigma (a:b OR c:d) direct:project:alpha", "o.q": "env:prod" })).toBe(4);
});

describe("the query the filters ask", () => {
  const work = "fs_d6jc2s8fctc5g3p2m7g0";

  it("sends the scope and the query alone", () => {
    const filters: RecordFilters = {
      pathPrefix: "atlas",
      storageIDs: [work],
      query: "project:atlas runs -owner:* size:>=1KiB modified:<now-30d direct:retention:keep refresh:never,truncated",
    };

    expect(recordPathQuery(filters, { field: "file_size", dir: "desc" }, "c1")).toEqual({
      filter: {
        storage_ids: [work],
        under_path: "atlas",
        strictly_under: true,
        query: "project:atlas runs -owner:* size:>=1KiB modified:<now-30d direct:retention:keep refresh:never,truncated",
      },
      sort: "file_size",
      direction: "desc",
      limit: 200,
      cursor: "c1",
    });
  });

  it("asks the list with its default columns, no attribute among them, with GET", async () => {
    setGetAddressLimitForTest(MAX_GET_ADDRESS);
    const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json({ items: [], total: 0, next_cursor: null }));
    vi.stubGlobal("fetch", fetcher);
    try {
      await queryPaths(recordPathQuery({ pathPrefix: "", storageIDs: [work], itemAttributes: [] }, { field: "path", dir: "asc" })!);
    } finally {
      vi.unstubAllGlobals();
    }
    expect(fetcher.mock.calls[0]?.[0]).toBe(`/api/v1/paths?storage_ids=${work}&under_path=&strictly_under=true&sort=path&direction=asc&item_attributes=&limit=200`);
    expect(fetcher.mock.calls[0]?.[1]?.method).toBeUndefined();
  });

  it("names a machine only where no storage is named, and asks nothing of an empty storage list", () => {
    expect(pathFilter({ machineID: "mch_d6jc2rofctc5g3p2m7f0" })).toEqual({ machine: { id: "mch_d6jc2rofctc5g3p2m7f0" } });
    expect(pathFilter({ machineID: "mch_d6jc2rofctc5g3p2m7f0", storageIDs: [work] })).toEqual({ storage_ids: [work] });
    // under_path needs exactly one storage.
    expect(pathFilter({ pathPrefix: "atlas" })).toEqual({});
    expect(pathFilter({ storageIDs: [] })).toBeNull();
    // A query that cannot be split is not asked.
    expect(pathFilter({ query: "atlas \\" })).toBeNull();
    expect(recordPathQuery({ storageIDs: [] }, { field: "path", dir: "asc" })).toBeNull();
  });

  it("groups one key's values without that key's own filters", () => {
    const filters: RecordFilters = { query: "project:atlas kind:run -project:* -project:tmp \"size\":big" };

    expect(tagGroupQuery(filters, "project", "size", 20)).toEqual({
      filter: { query: "kind:run -project:tmp \"size\":big" },
      include: ["groups"],
      group_by: ["project"],
      group_sort: "file_size",
      group_limit: 20,
    });
    expect(tagGroupQuery(filters, "kind", "count", 20)?.group_sort).toBe("paths");
    expect(tagGroupQuery(filters, "size", "count", 20)?.filter?.query).toBe("project:atlas kind:run -project:* -project:tmp");
    // A query of only that key's filters is no query.
    expect(tagGroupQuery({ query: "project:atlas" }, "project", "count", 20)?.filter).toEqual({});
  });

  // The list leaves the location's own row out, so a value counts the paths choosing it lists.
  it("counts the paths inside a location, never the location itself", () => {
    const work = "fs_d6jc2u0fctc5g3p2m7hg";
    expect(tagGroupQuery({ pathPrefix: "atlas", storageIDs: [work] }, "project", "count", 20)).toEqual({
      filter: { storage_ids: [work], under_path: "atlas", strictly_under: true },
      include: ["groups"],
      group_by: ["project"],
      group_sort: "paths",
      group_limit: 20,
    });
  });
});

it("reads a registered path into the row's shape", () => {
  const path: Path = {
    storage_id: "bk_d6jc2u0fctc5g3p2m7hg",
    path: "atlas/2026/",
    registered_at: "2026-11-19T12:00:00.000000000Z",
    updated_at: "2026-11-19T12:00:00.000000000Z",
    description: "Atlas results",
    tags: { project: "atlas" },
    effective_tags: { project: { value: "atlas", inherited: false, inherited_from: null }, site: { value: "lab-2", inherited: true, inherited_from: "" } },
    attributes: { "git.commit": "abc" },
    registration_method: "manual",
    observation: {
      observed_at: "2026-11-24T03:10:00.000000000Z", current_through: "2026-11-24T03:10:00.000000000Z",
      source: "inventory",
      inventory_id: "inv_d6jd41gfctc5g3p2m7j0",
      kind: "object_and_prefix",
      coverage: "truncated",
      entry: { size_bytes: 7, allocated_bytes: null, last_modified_at: null },
      subtree: { file_count: 310, size_bytes: 8246337208, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0, last_modified_at: "2026-10-02T11:00:00.000000000Z" },
      exclusions: { permission_denied: 1, nested_mount: 0, symlink: 2, over_budget: 3, io_error: 0 },
    },
  };

  expect(rowFields(path)).toEqual({
    storage_id: path.storage_id,
    path: "atlas/2026/",
    registered: true,
    registration_method: "manual",
    registered_at: path.registered_at,
    description: "Atlas results",
    attributes: { "git.commit": "abc" },
    // An inherited tag names the path it is set on; the root is the empty path.
    tags: { project: { value: "atlas", inherited_from: null }, site: { value: "lab-2", inherited_from: "" } },
    kind: "object_and_prefix",
    coverage: "truncated",
    exact: { bytes: 7, allocated_bytes: null, modified_at: null },
    stats: { bytes: 8246337208, unsized_files: 0, allocated_bytes: null, unmeasured_entries: 0, count: 310, modified_at: "2026-10-02T11:00:00.000000000Z" },
    observed_at: "2026-11-24T03:10:00.000000000Z", current_through: "2026-11-24T03:10:00.000000000Z",
    observation_source: "inventory",
    observation_run: null,
    exclusions: { budget: 3, io_error: 0, nested_mount: 0, permission_denied: 1, symlink: 2 },
  });
  expect(rowFields({ ...path, observation: null })).toMatchObject({ kind: null, coverage: null, exact: null, stats: null, observed_at: null, observation_source: null, exclusions: null });
});

it("names every time field's windows in one wording", () => {
  expect(registeredPresetChoices.map((choice) => choice.label)).toEqual(["In the last 24 hours", "In the last 7 days", "In the last 30 days"]);
  expect(refreshedPresetChoices.map((choice) => choice.label)).toEqual(["In the last 24 hours", "In the last 7 days", "More than 7 days ago", "More than 30 days ago", "More than 90 days ago"]);
  expect(modifiedPresetChoices.at(-1)).toEqual({ label: "More than 1 year ago", match: "<now-365d" });
});
