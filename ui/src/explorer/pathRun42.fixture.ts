import type { Path } from "../api/v1/paths";

// PathRun42 from the v1 contract.
export const pathRun42 = {
  storage_id: "fs_d6jc2s8fctc5g3p2m7g0",
  path: "atlas/runs/42",
  registered_at: "2026-11-20T09:30:00.000000000Z",
  updated_at: "2026-11-25T16:49:12.301554870Z",
  description: "Run 42: baseline",
  tags: { retention: "scratch" },
  effective_tags: {
    project: { value: "atlas", inherited: true, inherited_from: "atlas" },
    retention: { value: "scratch", inherited: false, inherited_from: null },
    site: { value: "lab-2", inherited: true, inherited_from: "" },
  },
  attributes: { "git.commit": "a1b2c3d", seed: 7, complete: true },
  registration_method: "manual",
  observation: {
    observed_at: "2026-11-25T16:48:43.007311250Z", current_through: "2026-11-25T16:48:43.007311250Z",
    source: "live",
    inventory_id: null,
    kind: "directory",
    coverage: "full",
    entry: null,
    subtree: {
      file_count: 1204,
      size_bytes: 52143817216,
      allocated_bytes: 52144021504,
      unsized_files: 0,
      unmeasured_entries: 0,
      last_modified_at: "2026-11-20T09:12:44.000000000Z",
    },
    exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, over_budget: 0, io_error: 0 },
  },
} satisfies Path;
