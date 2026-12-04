import { expect, it } from "vitest";
import type { Entry } from "../api/v1/contents";
import { legacyChild, pathRowFromRegistration } from "./legacyRows";
import { pathRun42 } from "./pathRun42.fixture";

const run42 = {
  ...pathRun42,
  observation: {
    ...pathRun42.observation,
    exclusions: { ...pathRun42.observation.exclusions, symlink: 2, over_budget: 1 },
  },
};

it("reads a registered path's tags, figures and exclusions in the contract's words", () => {
  expect(pathRowFromRegistration(run42)).toMatchObject({
    registered: true,
    registered_at: run42.registered_at,
    tags: { project: { value: "atlas", inherited_from: "atlas" }, retention: { value: "scratch", inherited_from: null }, site: { value: "lab-2", inherited_from: "" } },
    kind: "directory",
    exact: null,
    stats: { count: 1204, bytes: 52143817216, modified_at: "2026-11-20T09:12:44.000000000Z" },
    observed_at: run42.observation.observed_at,
    observation_source: "live",
    exclusions: { symlink: 2, budget: 1 },
  });
  expect(pathRowFromRegistration({ ...run42, observation: null })).toMatchObject({ kind: null, stats: null, observed_at: null, coverage: null });
});

it("keeps the space on disk a registered path's refresh recorded, and none where it recorded none", () => {
  expect(pathRowFromRegistration(run42).stats?.allocated_bytes).toBe(52144021504);
  const unrecorded = { ...run42.observation, subtree: { ...run42.observation.subtree, allocated_bytes: null } };
  expect(pathRowFromRegistration({ ...run42, observation: unrecorded }).stats?.allocated_bytes).toBeNull();
});

const base = { raw_key: null, entry: null, subtree: null, issue: null, raw_link_target: null, registration: null } satisfies Partial<Entry>;

it("lists a registered folder, a file, and a name that is not UTF-8 as rows", () => {
  const folder = legacyChild(run42.storage_id, { ...base, path: "atlas/runs/42", display_name: "42", kind: "directory", registration: run42 });
  expect(folder).toMatchObject({ path: "atlas/runs/42", registered: true, description: "Run 42: baseline", type: "directory", navigable: true, listing_exact: null });

  const file = legacyChild(run42.storage_id, { ...base, path: "atlas/runs/config.yaml", display_name: "config.yaml", kind: "file", entry: { size_bytes: 13345, allocated_bytes: 16384, last_modified_at: "2026-11-20T09:12:44.000000000Z" } });
  expect(file).toMatchObject({ registered: false, type: "file", navigable: false, listing_exact: { bytes: 13345, modified_at: "2026-11-20T09:12:44.000000000Z" } });
  expect(file.key_base64).toBeUndefined();

  const raw = legacyChild(run42.storage_id, { ...base, path: null, display_name: "caf�", raw_key: "Y2Fm6Q==", kind: "file" });
  expect(raw).toMatchObject({ path: "caf�", key_base64: "Y2Fm6Q==", navigable: false, registered: false });
});

it("lists a key that is an object and a prefix as a folder with its subtree's figures", () => {
  const both = legacyChild("bk_d6jc2u0fctc5g3p2m7hg", { ...base, path: "atlas/", display_name: "atlas/", kind: "object_and_prefix", entry: { size_bytes: 1, allocated_bytes: null, last_modified_at: null }, subtree: { file_count: 3, size_bytes: 30, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0, last_modified_at: null } });
  expect(both).toMatchObject({ type: "prefix", navigable: true, listing_exact: null, listing_stats: { count: 3, bytes: 30, modified_at: null } });
});
