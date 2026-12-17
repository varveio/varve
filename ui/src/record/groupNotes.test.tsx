import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { GroupAnswer, Grouping, PathGroup } from "./group";
import { measureText } from "./group";
import { figureNotes, figuresStep, GroupNotes, type InventoryKind } from "./groupNotes";
import type { PathGroupValue } from "./model";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const BUCKET = "bk_atlas";
const LISTED = "2026-11-24T03:10:00.000000000Z";

/** figures is a value of a group, or the summary, with the counters a note reads. */
function figures(counters: Partial<PathGroupValue> = {}): PathGroupValue {
  return {
    value: "dana", path_count: 4, file_count: 10, size_bytes: 1000, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0,
    size_unknown_count: 0, allocation_unknown_count: 0, estimated_storage_cost: null, cost_unknown_count: 0, last_modified_at: null,
    unobserved_count: 0, uncounted_count: 0, counted_above_count: 0, truncated_count: 0, oldest_observed_at: null, newest_observed_at: null,
    ...counters,
  } as PathGroupValue;
}

function answer(summary: PathGroupValue, values = [summary]): GroupAnswer {
  const rows: PathGroup = { basis: "partition", storages: [{ storage_id: BUCKET, basis: "partition", pricing: null }], overlaps: false, total_values: values.length, values };
  return { rows, summary: summary as unknown as GroupAnswer["summary"] };
}

/**
 * serve answers the reads the notes make, as `varve serve` would for one Bucket read live (or not,
 * `live`) whose inventory, managed or imported (`ownership`, `prefix`), lists nothing at
 * `projects/new/`, registered after it and never refreshed, and lists `projects/moved/`, relinked
 * after it: each path's summary counts it as find finds it. The Bucket's stored figures are counted,
 * or none of them (`counted`); a path was registered after the listing and never refreshed
 * (`leftOut`), or refreshed after it (`refreshedAfter`), which a count may leave with no figure; the
 * root was never refreshed (`root`). It records each request's method and route, and each query of
 * paths.
 */
function serve({ live = true, readOnly = false, ownership = "managed", prefix = null as string | null, counted = true, leftOut = false, refreshedAfter = false, root = false } = {}) {
  const requests: string[] = [];
  const queries: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://varve.test");
    requests.push(`${init?.method ?? "GET"} ${url.pathname}`);
    if (url.pathname.endsWith("/record")) return Response.json({ server: { read_only: readOnly } });
    if (url.pathname.endsWith(`/storage/${BUCKET}`)) return Response.json({ id: BUCKET, slug: "atlas", kind: "bucket", inventory_id: "inv_1", live_listing: live });
    if (url.pathname.endsWith("/inventories/inv_1")) return Response.json({ id: "inv_1", ownership, scope_prefix: prefix, result: { listing_finished_at: LISTED } });
    const query = JSON.parse(String(init?.body ?? "{}"));
    queries.push(String(init?.body));
    if (query.limit === 1) {
      const found = leftOut || refreshedAfter && String(query.filter?.query).includes(`refreshed:>"${LISTED}"`);
      return Response.json({ items: found ? [{ path: "projects/new/" }] : [], next_cursor: null });
    }
    if (query.filter?.under_path === "projects/new/" || root && query.filter?.under_path === "") return Response.json({ items: [], summary: figures({ unobserved_count: 1 }) });
    if (query.filter?.under_path === "projects/moved/") return Response.json({ items: [], summary: figures({ uncounted_count: 1 }) });
    if (query.include?.includes("summary")) return Response.json({ items: [], summary: counted ? figures() : figures({ file_count: null, uncounted_count: 1 }) });
    const never = String(query.filter?.query).includes("refresh:never");
    return Response.json({ items: never ? [...root ? [{ path: "" }] : [], { path: "projects/new/" }] : [{ path: "projects/moved/" }], next_cursor: null });
  }));
  return Object.assign(requests, { queries });
}

function renderNotes(shown: GroupAnswer, group: Grouping = { rows: "owner", measure: { kind: "size" } }) {
  render(<QueryClientProvider client={new QueryClient()}><GroupNotes answer={shown} filters={{ storageIDs: [BUCKET], query: "owner:dana" }} group={group} /></QueryClientProvider>);
}

it("says, as find does, which paths add no figure of their own", () => {
  expect(figureNotes(figures({ unobserved_count: 1, uncounted_count: 1, counted_above_count: 1 }), "Size", false).map((note) => note.text)).toEqual([
    "1 path was never refreshed and is not in Size.",
    "1 path has no figures yet and is not in Size.",
    "1 path has no figures of its own yet; its files are in Size under the registered path above it.",
  ]);
  expect(figureNotes(figures({ unobserved_count: 3, uncounted_count: 2, counted_above_count: 2 }), "Files", true).map((note) => note.text)).toEqual([
    "3 paths were registered after the inventory in use, which lists nothing there, and are not in Files.",
    "2 paths have no figures yet and are not in Files.",
    "2 paths have no figures of their own yet; their files are in Files under the registered paths above them.",
  ]);
  expect(figureNotes(figures(), "Size", false)).toEqual([]);
});

it("chooses the one command that gives a path figures, as find and show choose it", () => {
  // The cells [kind, live, uncounted, unlisted] that have a step on a server that writes; every
  // other has none.
  const steps = new Map<string, ReturnType<typeof figuresStep>>([
    ["managed,true,true,false", "count"], ["managed,false,true,false", "count"],
    ["imported_whole,true,true,false", "count"], ["imported_whole,false,true,false", "count"],
    ["managed,true,false,true", "refresh"], ["none,true,false,true", "refresh"],
  ]);
  for (const kind of ["managed", "imported_whole", "imported_prefix", "none"] as InventoryKind[]) {
    for (const live of [true, false]) {
      for (const uncounted of [true, false]) {
        for (const unlisted of [true, false]) {
          const cell = [kind, live, uncounted, unlisted].join(",");
          expect(figuresStep(kind, live, false, uncounted, unlisted), cell).toBe(steps.get(cell) ?? null);
          expect(figuresStep(kind, live, true, uncounted, unlisted), `${cell} on a read-only server`).toBeNull();
        }
      }
    }
  }
});

it("gives no count where a path registered after the listing may have no figure after it", async () => {
  const requests = serve({ counted: false, leftOut: true });
  renderNotes(answer(figures({ uncounted_count: 2 })));
  const notes = await screen.findByRole("note", { name: "What these figures leave out" });
  await waitFor(() => expect(requests.queries.some((query) => query.includes('"limit":1'))).toBe(true));
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(within(notes).queryByRole("button")).toBeNull();
  const asked = JSON.parse(requests.queries.find((query) => query.includes('"limit":1')) ?? "{}");
  expect(asked.filter.query).toBe(`(owner:dana) ((registered:>"${LISTED}" refresh:never) OR refreshed:>"${LISTED}")`);

  cleanup();
  const imported = serve({ ownership: "external", counted: false });
  renderNotes(answer(figures({ uncounted_count: 2 })));
  expect(await screen.findByRole("button", { name: "Copy command: varve inventory count atlas" })).toBeTruthy();
  const importedAsked = JSON.parse(imported.queries.find((query) => query.includes('"limit":1')) ?? "{}");
  expect(importedAsked.filter.query).toBe(`(owner:dana) ((registered:>"${LISTED}" refresh:never) OR refreshed:>"${LISTED}")`);
});

it("gives no count where a path refreshed after a managed listing keeps its newer figure through it", async () => {
  // Refreshed while no inventory was in use, then the listing put back in use: a count keeps the
  // newer observation, measured after the listing, and gives the path no figure.
  const requests = serve({ counted: false, refreshedAfter: true });
  renderNotes(answer(figures({ uncounted_count: 2 })));
  const notes = await screen.findByRole("note", { name: "What these figures leave out" });
  await waitFor(() => expect(requests.queries.some((query) => query.includes('"limit":1'))).toBe(true));
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(within(notes).queryByRole("button")).toBeNull();
});

it("measures no root: its refresh lists the Bucket anew", async () => {
  serve({ root: true });
  renderNotes(answer(figures({ unobserved_count: 2 })));
  const notes = await screen.findByRole("note", { name: "What these figures leave out" });
  expect(await within(notes).findByRole("button", { name: "Copy command: varve refresh atlas:projects/new/" })).toBeTruthy();
  expect(within(notes).getByText("To measure the first:")).toBeTruthy();
});

it("notes the never-refreshed and counted-above paths with the steps that give them figures, from the record alone", async () => {
  const requests = serve();
  renderNotes(answer(figures({ unobserved_count: 1, counted_above_count: 1 })));

  const notes = await screen.findByRole("note", { name: "What these figures leave out" });
  expect(within(notes).getByText("1 path was never refreshed and is not in Size.")).toBeTruthy();
  expect(await within(notes).findByRole("button", { name: "Copy command: varve refresh atlas:projects/new/" })).toBeTruthy();
  expect(within(notes).getByText("To measure it:")).toBeTruthy();
  // A path with no stored figures of its own in a counted Bucket: its step depends on what the
  // inventory lists there, which the page does not read, so the note gives no command.
  expect(within(notes).getByText("1 path has no figures of its own yet; its files are in Size under the registered path above it.")).toBeTruthy();
  expect(within(notes).getAllByRole("button")).toHaveLength(1);
  expect(requests).toContain(`GET /api/v1/inventories/inv_1`);
  // Choosing a step reads no inventory: no usage read.
  expect(requests.filter((request) => request.endsWith("/usage"))).toEqual([]);

  cleanup();
  serve({ counted: false });
  renderNotes(answer(figures({ counted_above_count: 1 })));
  expect(await screen.findByRole("button", { name: "Copy command: varve inventory count atlas" })).toBeTruthy();
});

it("names the inventory that lists nothing, with no step, where the Bucket is not read live", async () => {
  const requests = serve({ live: false });
  renderNotes(answer(figures({ unobserved_count: 1 })));

  const notes = await screen.findByRole("note", { name: "What these figures leave out" });
  expect(await within(notes).findByText("1 path was registered after the inventory in use, which lists nothing there, and is not in Size.")).toBeTruthy();
  await waitFor(() => expect(requests.filter((request) => request === "POST /api/v1/paths/query").length).toBeGreaterThan(1));
  expect(within(notes).queryByRole("button")).toBeNull();
});

it("gives an imported listing of the whole Bucket a count and no refresh, and one of a prefix no step", async () => {
  serve({ ownership: "external", counted: false });
  renderNotes(answer(figures({ unobserved_count: 1, uncounted_count: 1 })));
  let notes = await screen.findByRole("note", { name: "What these figures leave out" });
  expect(await within(notes).findByRole("button", { name: "Copy command: varve inventory count atlas" })).toBeTruthy();
  expect(within(notes).getAllByRole("button")).toHaveLength(1);

  cleanup();
  const requests = serve({ ownership: "external", prefix: "projects/", counted: false });
  renderNotes(answer(figures({ uncounted_count: 2 })));
  notes = await screen.findByRole("note", { name: "What these figures leave out" });
  await waitFor(() => expect(requests).toContain(`GET /api/v1/inventories/inv_1`));
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(within(notes).queryByRole("button")).toBeNull();
});

it("suggests no step and looks for none on a read-only server", async () => {
  const requests = serve({ readOnly: true });
  renderNotes(answer(figures({ unobserved_count: 2, counted_above_count: 1 })));

  await waitFor(() => expect(requests).toContain("GET /api/v1/record"));
  const notes = await screen.findByRole("note", { name: "What these figures leave out" });
  expect(within(notes).getByText("2 paths were never refreshed and are not in Size.")).toBeTruthy();
  expect(within(notes).getByText("1 path has no figures of its own yet; its files are in Size under the registered path above it.")).toBeTruthy();
  expect(within(notes).queryByRole("button")).toBeNull();
  expect(requests.filter((request) => request !== "GET /api/v1/record")).toEqual([]);
});

it("says nothing where every path adds its figures, and nothing of storage under a record measure", async () => {
  serve();
  renderNotes(answer(figures()));
  expect(screen.queryByRole("note")).toBeNull();

  cleanup();
  renderNotes(answer(figures({ unobserved_count: 1 })), { rows: "owner", measure: { kind: "paths" } });
  expect(screen.queryByRole("note")).toBeNull();
});

it("marks a cost a lower bound as find does, and says what the mark and the paths of no known cost mean", async () => {
  serve();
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
  const notes = await screen.findByRole("note", { name: "What these figures leave out" });
  expect(within(notes).getByText(/Estimated at 24 Nov 2026 list prices, in USD; bills and savings may differ\. ≥ covers only the priced part at the rates used\. Cost \/ month leaves out the paths that have no known cost/)).toBeTruthy();
});
