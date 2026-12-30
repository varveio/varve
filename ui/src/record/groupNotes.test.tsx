import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { GroupAnswer, Grouping, PathGroup } from "./group";
import { measureText } from "./group";
import { figureNotes, GroupNotes, listedNothing } from "./groupNotes";
import type { PathGroupValue } from "./model";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const BUCKET = "bk_atlas";

/** figures is a value of a group, or the summary, with the counters a note reads. */
function figures(counters: Partial<PathGroupValue> = {}): PathGroupValue {
  return {
    value: "dana", path_count: 4, file_count: 10, size_bytes: 1000, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0,
    size_unknown_count: 0, allocation_unknown_count: 0, estimated_storage_cost: null, cost_unknown_count: 0, last_modified_at: null,
    unobserved_count: 0, without_stored_totals_count: 0, totals_in_ancestor_count: 0, truncated_count: 0, oldest_observed_at: null, newest_observed_at: null,
    ...counters,
  } as PathGroupValue;
}

function answer(summary: PathGroupValue, values = [summary]): GroupAnswer {
  const rows: PathGroup = { basis: "partition", storages: [{ storage_id: BUCKET, basis: "partition", pricing: null }], overlaps: false, total_values: values.length, values };
  return { rows, summary: summary as unknown as GroupAnswer["summary"] };
}

/** renderNotes renders the notes of `shown`, and returns the stubbed fetch, which the notes never call. */
function renderNotes(shown: GroupAnswer, group: Grouping = { rows: "owner", measure: { kind: "size" } }) {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);
  render(<GroupNotes answer={shown} basis="logical" group={group} />);
  return fetcher;
}

it("says, as find does, which paths add no figure of their own", () => {
  expect(figureNotes(figures({ unobserved_count: 1, without_stored_totals_count: 1, totals_in_ancestor_count: 1 }), "Size", false).map((note) => note.text)).toEqual([
    "1 path was never refreshed and is not in Size.",
    "1 path has no stored totals yet and is not in Size; an inventory analysis stores them (varve inventory analyze --help).",
    "1 path has no stored totals of its own yet; its files are in Size under the registered path above it; an inventory analysis stores them (varve inventory analyze --help).",
  ]);
  expect(figureNotes(figures({ unobserved_count: 3, without_stored_totals_count: 2, totals_in_ancestor_count: 2 }), "Files", true).map((note) => note.text)).toEqual([
    "3 paths were registered after the inventory in use, which lists nothing there, and are not in Files.",
    "2 paths have no stored totals yet and are not in Files; an inventory analysis stores them (varve inventory analyze --help).",
    "2 paths have no stored totals of their own yet; their files are in Files under the registered paths above them; an inventory analysis stores them (varve inventory analyze --help).",
  ]);
  expect(figureNotes(figures(), "Size", false)).toEqual([]);
});

it("says the paths never refreshed were registered after the inventory where every storage is a Bucket on the partition rule", () => {
  const bucket = { storage_id: BUCKET, basis: "partition", pricing: null } as const;
  expect(listedNothing({ basis: "partition", storages: [bucket] })).toBe(true);
  expect(listedNothing({ basis: "partition", storages: [bucket, { ...bucket, storage_id: "fs_work" }] })).toBe(false);
  expect(listedNothing({ basis: "subtree", storages: [{ ...bucket, basis: "subtree" }] })).toBe(false);
  expect(listedNothing({ basis: "mixed", storages: [bucket, { ...bucket, basis: "subtree" }] })).toBe(false);
});

it("notes the paths that add no figure of their own with no command, and reads nothing", () => {
  const fetcher = renderNotes(answer(figures({ unobserved_count: 1, without_stored_totals_count: 2, totals_in_ancestor_count: 1 })));
  const notes = screen.getByRole("note", { name: "What these figures leave out" });
  expect(within(notes).getByText("1 path was registered after the inventory in use, which lists nothing there, and is not in Size.")).toBeTruthy();
  expect(within(notes).getByText("2 paths have no stored totals yet and are not in Size; an inventory analysis stores them (varve inventory analyze --help).")).toBeTruthy();
  expect(within(notes).getByText("1 path has no stored totals of its own yet; its files are in Size under the registered path above it; an inventory analysis stores them (varve inventory analyze --help).")).toBeTruthy();
  expect(within(notes).queryByRole("button")).toBeNull();
  expect(fetcher).not.toHaveBeenCalled();
});

it("says nothing where every path adds its figures, and nothing of storage under a record measure", () => {
  renderNotes(answer(figures()));
  expect(screen.queryByRole("note")).toBeNull();

  cleanup();
  renderNotes(answer(figures({ unobserved_count: 1 })), { rows: "owner", measure: { kind: "paths" } });
  expect(screen.queryByRole("note")).toBeNull();
});

it("marks a cost a lower bound as find does, and says what the mark and the paths of no known cost mean", () => {
  const cost = (monthly: string, unpriced = 0) => ({ monthly_usd: monthly, billable_bytes: 1000, unpriced_objects: unpriced, unpriced_bytes: unpriced ? 10 : 0, price_basis: "list" });
  const whole = figures({ estimated_storage_cost: cost("12.400000") } as Partial<PathGroupValue>);
  const unpriced = figures({ estimated_storage_cost: cost("12.400000", 3) } as Partial<PathGroupValue>);
  const uncosted = figures({ cost_unknown_count: 1, estimated_storage_cost: cost("0.200000") } as Partial<PathGroupValue>);
  const small = figures({ estimated_storage_cost: cost("0.200000") } as Partial<PathGroupValue>);
  expect(measureText(whole, { kind: "cost" }, "length")).toBe("$12");
  expect(measureText(unpriced, { kind: "cost" }, "length")).toBe("≥$12");
  expect(measureText(uncosted, { kind: "cost" }, "length")).toBe("≥$0");
  expect(measureText(small, { kind: "cost" }, "length")).toBe("<$1");

  const shown = answer(uncosted, [uncosted, small]);
  shown.rows.storages[0].pricing = { rates_as_of: "2026-11-24T00:00:00Z", service: "aws-s3" } as PathGroup["storages"][number]["pricing"];
  renderNotes(shown, { rows: "owner", measure: { kind: "cost" } });
  const notes = screen.getByRole("note", { name: "What these figures leave out" });
  expect(within(notes).getByText(/Estimated at 24 Nov 2026 list prices, in USD; bills and savings may differ\. ≥ covers only the priced part at the rates used\. Cost \/ month leaves out the paths that have no known cost/)).toBeTruthy();
});
