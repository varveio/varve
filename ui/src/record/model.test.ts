import { describe, expect, it } from "vitest";
import type { Path } from "../api/v1/paths";
import { activeRecordFilterCount, formatSizeInput, parseSizeInput, pathFilter, recordPathQuery, rowFields, rowModifiedAt, scopeRowMatches, sortRows, tagGroupQuery, withoutScopeRow, type RecordFilters, type RecordRow, type RowFields } from "./model";

describe("size input", () => {
  // The same cases as the CLI's TestParseSizeUnits, so both accept the same sizes.
  it("reads the CLI's size forms", () => {
    for (const [value, want] of [
      ["0", 0], ["512", 512], ["512B", 512], ["1k", 1024], ["1KiB", 1024], ["1KB", 1000],
      ["10G", 10 * 1024 ** 3], ["10 GiB", 10 * 1024 ** 3], ["10GB", 10e9], ["1.5T", 1.5 * 1024 ** 4], ["2P", 2 * 1024 ** 5],
    ] as const) {
      expect(parseSizeInput(value)).toBe(want);
    }
    for (const value of ["", "G", "1.G", "1e3", "-5", "8EiB", "99999P"]) {
      expect(parseSizeInput(value)).toBeUndefined();
    }
  });

  it("writes whole binary units back", () => {
    expect(formatSizeInput(10 * 1024 ** 3)).toBe("10G");
    expect(formatSizeInput(1024 ** 2)).toBe("1M");
    expect(formatSizeInput(1500)).toBe("1500");
  });
});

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

    expect(sortRows(rows, "modified").map((row) => row.path)).toEqual(["old", "new", "unknown"]);
    expect(sortRows(rows, "modified-desc").map((row) => row.path)).toEqual(["new", "old", "unknown"]);
  });
});

it("matches direct tags only on the path itself, including during an effective facet", () => {
  const filters = { tags: { project: ["alpha"] }, directTags: { project: ["alpha"] } };
  const own = { path: "catalog", tags: { project: { value: "alpha", inherited_from: null } } };
  const inherited = { path: "catalog/child", tags: { project: { value: "alpha", inherited_from: "catalog" } } };

  expect(scopeRowMatches(own, filters, "project")).toBe(true);
  expect(scopeRowMatches(inherited, filters, "project")).toBe(false);
  expect(activeRecordFilterCount({ "t.project": "alpha", "dt.project": "alpha" })).toBe(2);
});

describe("the query the filters ask", () => {
  const work = "fs_d6jc2s8fctc5g3p2m7g0";

  it("translates every filter to its PathFilter member", () => {
    const filters: RecordFilters = {
      pathPrefix: "atlas",
      storageIDs: [work],
      tags: { project: ["atlas"], empty: [] },
      directTags: { retention: ["keep"] },
      terms: ["runs"],
      observed: ["never", "truncated"],
      tagsMissing: ["owner"],
      registeredAtGTE: "2026-11-01T00:00:00.000000000Z",
      observedAtLT: "2026-11-20T00:00:00.000000000Z",
      modifiedAtGTE: "2026-10-01T00:00:00.000000000Z",
      modifiedAtLT: "2026-11-01T00:00:00.000000000Z",
      sizeGTE: 1024,
    };

    expect(recordPathQuery(filters, { field: "size_bytes", dir: "desc" }, "c1")).toEqual({
      filter: {
        storage_ids: [work],
        under_path: "atlas",
        terms: ["runs"],
        effective_tags: { project: ["atlas"] },
        tags: { retention: ["keep"] },
        missing_tags: ["owner"],
        observation_status: ["never", "truncated"],
        registered_at: { gte: "2026-11-01T00:00:00.000000000Z" },
        observed_at: { lt: "2026-11-20T00:00:00.000000000Z" },
        last_modified_at: { gte: "2026-10-01T00:00:00.000000000Z", lt: "2026-11-01T00:00:00.000000000Z" },
        size_bytes: { gte: 1024, lt: undefined },
      },
      sort: "size_bytes",
      direction: "desc",
      limit: 200,
      cursor: "c1",
    });
  });

  it("names a machine only where no storage is named, and asks nothing of an empty storage list", () => {
    expect(pathFilter({ machineID: "mch_d6jc2rofctc5g3p2m7f0", tags: {} })).toEqual({ machine: { id: "mch_d6jc2rofctc5g3p2m7f0" } });
    expect(pathFilter({ machineID: "mch_d6jc2rofctc5g3p2m7f0", storageIDs: [work], tags: {} })).toEqual({ storage_ids: [work] });
    // under_path needs exactly one storage.
    expect(pathFilter({ pathPrefix: "atlas", tags: {} })).toEqual({});
    expect(pathFilter({ storageIDs: [], tags: {} })).toBeNull();
    expect(recordPathQuery({ storageIDs: [], tags: {} }, { field: "path", dir: "asc" })).toBeNull();
  });

  it("groups one key's values without that key's own filters", () => {
    const filters: RecordFilters = { tags: { project: ["atlas"], kind: ["run"] }, tagsMissing: ["project"] };

    expect(tagGroupQuery(filters, "project", "size", 20)).toEqual({
      filter: { effective_tags: { kind: ["run"] } },
      include: ["groups"],
      group_by: ["project"],
      group_sort: "size_bytes",
      group_limit: 20,
    });
    expect(tagGroupQuery(filters, "kind", "count", 20)?.group_sort).toBe("path_count");
  });

  // A location's own row comes back in the same answer as the group it is part of.
  it("asks the first path in path order when the filters name one storage", () => {
    const work = "fs_d6jc2u0fctc5g3p2m7hg";
    expect(tagGroupQuery({ pathPrefix: "atlas", storageIDs: [work], tags: {} }, "project", "count", 20)).toEqual({
      filter: { storage_ids: [work], under_path: "atlas" },
      include: ["groups", "items"],
      sort: "path",
      direction: "asc",
      limit: 1,
      group_by: ["project"],
      group_sort: "path_count",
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
    observation: {
      observed_at: "2026-11-24T03:10:00.000000000Z",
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
    registered_at: path.registered_at,
    description: "Atlas results",
    attributes: { "git.commit": "abc" },
    // An inherited tag names the path it is set on; the root is the empty path.
    tags: { project: { value: "atlas", inherited_from: null }, site: { value: "lab-2", inherited_from: "" } },
    kind: "object_and_prefix",
    coverage: "truncated",
    exact: { bytes: 7, allocated_bytes: null, modified_at: null },
    stats: { bytes: 8246337208, allocated_bytes: null, count: 310, modified_at: "2026-10-02T11:00:00.000000000Z" },
    observed_at: "2026-11-24T03:10:00.000000000Z",
    observation_source: "inventory",
    observation_run: null,
    exclusions: { budget: 3, io_error: 0, nested_mount: 0, permission_denied: 1, symlink: 2 },
  });
  expect(rowFields({ ...path, observation: null })).toMatchObject({ kind: null, coverage: null, exact: null, stats: null, observed_at: null, observation_source: null, exclusions: null });
});

describe("the location's own row in a key's values", () => {
  const value = (name: string | null, paths: number, size: number) => ({
    value: name, path_count: paths, file_count: paths * 10, size_bytes: size, allocated_bytes: null, last_modified_at: null,
    unsized_files: 0, unmeasured_entries: 0, size_unknown_count: 0, allocation_unknown_count: 0,
    estimated_storage_cost: null, cost_unknown_count: paths,
    unobserved_count: 0, truncated_count: 0, oldest_observed_at: null, newest_observed_at: null,
  });
  const scope = { path: "atlas", kind: "directory" as const, coverage: "full" as const, stats: { bytes: 100, count: 10, modified_at: null }, tags: { project: { value: "atlas", inherited_from: null } } };
  const group = (basis: "subtree" | "partition") => ({ basis, storages: [], overlaps: false, total_values: 2, values: [value("atlas", 3, 160), value("beta", 1, 40)] });

  // served is the location's row as the group's own answer gives it, tagged project=atlas.
  const served = (row: Pick<RowFields, "path" | "kind"> & Partial<Pick<RowFields, "coverage" | "exact" | "stats">>): Path => ({
    storage_id: "bk_d6jc2u0fctc5g3p2m7hg",
    path: row.path,
    registered_at: "2026-11-19T12:00:00.000000000Z",
    updated_at: "2026-11-19T12:00:00.000000000Z",
    description: null,
    tags: { project: "atlas" },
    effective_tags: { project: { value: "atlas", inherited: false, inherited_from: null } },
    attributes: {},
    observation: row.kind ? {
      observed_at: "2026-11-24T03:10:00.000000000Z",
      source: "live",
      inventory_id: null,
      kind: row.kind,
      coverage: row.coverage ?? "full",
      entry: row.exact ? { size_bytes: row.exact.bytes, allocated_bytes: null, last_modified_at: row.exact.modified_at } : null,
      subtree: row.stats ? { file_count: row.stats.count, size_bytes: row.stats.bytes, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0, last_modified_at: row.stats.modified_at } : null,
      exclusions: null,
    } : null,
  });

  // The measured folder's subtree stands in for its child's figure, here a child last found
  // absent: what is left of the value is no measurement, not 0 files and 0 B.
  it("leaves no figures for its value under the subtree rule", () => {
    const answer = { ...group("subtree"), values: [{ ...value("atlas", 2, 100), file_count: 10 }, value("beta", 1, 40)], first: served(scope) };
    expect(withoutScopeRow(answer, scope, { tags: {} }, "project")).toEqual([
      { ...value("atlas", 1, 100), file_count: null, size_bytes: null, cost_unknown_count: 2 },
      value("beta", 1, 40),
    ]);
  });

  it("keeps the figures of its value when it was never refreshed", () => {
    const answer = { ...group("subtree"), values: [{ ...value("atlas", 2, 100), unobserved_count: 1 }], first: served({ ...scope, kind: null, stats: null }) };
    expect(withoutScopeRow(answer, { ...scope, kind: null, stats: null }, { tags: {} }, "project")).toEqual([
      { ...value("atlas", 1, 100), file_count: 20, cost_unknown_count: 2 },
    ]);
  });

  it("keeps only the remaining path count for the location's value under the partition rule", () => {
    const answer = { ...group("partition"), first: served(scope) };
    expect(withoutScopeRow(answer, scope, { tags: {} }, "project")).toEqual([
      { ...value("atlas", 2, 160), file_count: null, size_bytes: null, cost_unknown_count: 0 },
      value("beta", 1, 40),
    ]);
  });

  // A Bucket object named by a key without a closing slash is no path's parent: `runner` added
  // its own 7 B beside it, so taking the object off leaves exactly that.
  it("takes an object's own entry off its value", () => {
    const object = { ...scope, path: "run", kind: "object" as const, stats: null, exact: { bytes: 3, modified_at: "2026-09-01T00:00:00Z" } };
    const answer = { ...group("subtree"), values: [{ ...value("atlas", 2, 10), file_count: 2, last_modified_at: "2026-10-01T00:00:00Z" }], first: served(object) };
    expect(withoutScopeRow(answer, object, { tags: {} }, "project")).toEqual([
      { ...value("atlas", 1, 7), file_count: 1, last_modified_at: "2026-10-01T00:00:00Z", cost_unknown_count: 2 },
    ]);
  });

  // The page cached `run` at 3 B; a refresh since found 5 B, and the group added those 5 B
  // beside runner's 7 B. What comes off is the row the group's own answer gives.
  it("takes off the object as the group's answer found it, not as the page cached it", () => {
    const cached = { ...scope, path: "run", kind: "object" as const, stats: null, exact: { bytes: 3, modified_at: null } };
    const answer = { ...group("subtree"), values: [{ ...value("atlas", 2, 12), file_count: 2 }], first: served({ ...cached, exact: { bytes: 5, modified_at: null } }) };
    expect(withoutScopeRow(answer, cached, { tags: {} }, "project")).toEqual([
      { ...value("atlas", 1, 7), file_count: 1, cost_unknown_count: 2 },
    ]);
  });

  // A file refreshed where a folder was stood in for the 7 B measured under it, so its 11 B
  // coming off leaves no known figure, not 0 B.
  it("leaves no figures for a file that stood in for a path below it", () => {
    const file = { ...scope, kind: "file" as const, stats: null, exact: { bytes: 11, modified_at: null } };
    const answer = { ...group("subtree"), values: [{ ...value("atlas", 2, 11), file_count: 1 }], first: served(file) };
    expect(withoutScopeRow(answer, file, { tags: {} }, "project")).toEqual([
      { ...value("atlas", 1, 11), file_count: null, size_bytes: null, cost_unknown_count: 2 },
    ]);
  });

  // The answer's first path is the location's own only when the filters matched it.
  it("leaves the values alone when the answer does not have its row", () => {
    expect(withoutScopeRow({ ...group("subtree"), first: null }, scope, { tags: {}, terms: ["nowhere"] }, "project")).toEqual(group("subtree").values);
    expect(withoutScopeRow({ ...group("subtree"), first: served({ ...scope, path: "atlas/2026" }) }, scope, { tags: {} }, "project")).toEqual(group("subtree").values);
  });
});
