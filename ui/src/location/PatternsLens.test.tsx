import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { components } from "../api/v1.gen";
import { machineKeys } from "../api/v1/machines";
import { archive, archiveRoot, fakeAPI, Failure, page, record } from "../test/v1";
import { atlasUsage, measure, usageChild } from "../test/v1-usage";
import { isBigOverview, pageQuery } from "../overview/analysis";
import { pathPatternsQuery, ownSplit, PatternsLens } from "./PatternsLens";
import { PatternsLine } from "./PatternsLine";

type Summary = components["schemas"]["PathPatterns"];

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const patternsURL = `/api/v1/storage/${archive.id}/path-patterns`;
const usageURL = `/api/v1/storage/${archive.id}/usage`;
const pathsURL = `/api/v1/storage/${archive.id}/paths`;

function summary(extra: Partial<Summary>): Summary {
  return {
    storage_id: archive.id, inventory_id: atlasUsage.inventory_id, path: "atlas/", observed_at: atlasUsage.observed_at, current_through: atlasUsage.current_through,
    algorithm_version: "sample-frozen-8", candidate_count: 0, coverage: "full", abstained: false, caps: [], sampled_file_count: 320,
    subtree: atlasUsage.subtree, direct: measure(2, 1024), covered: measure(0, 0), outside: atlasUsage.subtree, outside_unnamed_count: 0, outside_folder_marker_count: 0, outside_skipped_count: 0,
    outside_examples: [], descriptors: measure(0, 0), descriptor_files: [], immediate_folders: [], uncovered_branches: [], next_folder: null, largest_files: [], rows: [],
    ...extra,
  };
}

const counter = { placeholder: 1, name: null, type: "counter" as const, min: "001", max: "300", values: null, same_as_field: null, distinct: null, distinct_more_than: 256, distinct_numbers: null, range_status: "complete" as const, missing_count: 0, missing_examples: [], fixed_width: 3, calendar_timestamp: false, top_values: [{ value: "001", file_count: 1 }] };

const patternsAnswer = summary({
  covered: measure(300, 8245800000), outside: measure(22, 4200000),
  rows: [{ pattern: "2026/run-{1}.safetensors", group: 1, matched: measure(300, 8245800000), combination_count: null, possible_combination_count: null, fields: [counter], examples: ["2026/run-001.safetensors"] }],
  uncovered_branches: [{ name: "drafts", subtree: measure(10, 3661768), covered: measure(0, 0), unexplained_bytes: 3661768 }],
});

const folders = summary({
  abstained: true,
  immediate_folders: [{ name: "2026", subtree: measure(310, 8246337208), pattern_confirmed: true }, { name: "drafts", subtree: measure(10, 3661768), pattern_confirmed: false }],
  largest_files: [{ path: "2026/big.bin", size_bytes: 900000000, allocated_bytes: null }],
});

/** registeredBelow is the registered layer under atlas/: its 2026/ folder, with a description. Inside reads it; the Patterns tab does not. */
const registeredBelow = page([{ ...archiveRoot, path: "atlas/2026/", description: "Atlas results kept for the 2026 paper" }]);

/** Card is the tab with what the page reads for it: the usage and, where the server looks for patterns, the summary. */
function Card({ inventoryID = atlasUsage.inventory_id, kind = "bucket", offered, path = "atlas/", selfRegistered, sizeBasis, stored = false }: { inventoryID?: string; kind?: "filesystem" | "bucket"; offered: boolean; path?: string; selfRegistered: boolean; sizeBasis?: "logical"; stored?: boolean }) {
  const usage = useQuery(pageQuery(archive.id, path));
  // The page asks a registered path for its stored patterns at any size.
  const patterns = useQuery({ ...pathPatternsQuery(archive.id, path, inventoryID), enabled: offered && (stored || !isBigOverview(usage.data)) });
  return <PatternsLens inventoryID={inventoryID} kind={kind} offered={offered} patterns={patterns} relativePath={path} resource={{ id: archive.id, slug: archive.slug, sizeBasis }} selfRegistered={selfRegistered} usage={usage} />;
}

function renderInside(answers: Record<string, unknown>, { features = ["path-patterns"], kind, path, readOnly = false, selfRegistered = false, sizeBasis, stored = false }: { features?: string[]; kind?: "filesystem" | "bucket"; path?: string; readOnly?: boolean; selfRegistered?: boolean; sizeBasis?: "logical"; stored?: boolean } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const api = fakeAPI({ [usageURL]: atlasUsage, [pathsURL]: registeredBelow, ...answers });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features, read_only: readOnly } });
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}>
    <Card kind={kind} offered={features.includes("path-patterns")} path={path} selfRegistered={selfRegistered} sizeBasis={sizeBasis} stored={stored} />
  </QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  return { asked: (url: string) => api.fetcher.mock.calls.filter(([request]) => String(request).startsWith(url)).length };
}

it("says how much the patterns match and where most of the rest is, then each pattern in its folder, and opens one on its examples and values", async () => {
  renderInside({ [patternsURL]: patternsAnswer });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect(inside.getByRole("status", { name: "Reading what is inside" })).toBeTruthy();
  expect((await inside.findByText(/^1 pattern matches/)).textContent).toBe("1 pattern matches >99% of the size and 93% of the files");
  expect(inside.getByText("7.7 GiB · 300 files")).toBeTruthy();
  expect(inside.getByText("4.0 MiB · 22 files")).toBeTruthy();
  expect(inside.getByRole("link", { name: "drafts/" }).getAttribute("href")).toBe("/s/archive/atlas/drafts/?view=patterns");
  expect(inside.getByRole("button", { name: "Copy command: varve patterns archive:atlas/" })).toBeTruthy();
  expect(inside.getByText(/patterns learned from 320 names/)).toBeTruthy();

  // Its folder is one the answer does not size, so it leads with what the pattern holds.
  expect(inside.getByRole("heading", { name: "2026/" })).toBeTruthy();
  const row = inside.getByRole("button", { name: /^run-/, expanded: false });
  expect(row.textContent).toBe("run-001 – 300.safetensors7.7 GiB300 files");
  fireEvent.click(row);
  expect(within(inside.getByRole("list", { name: "Example files" })).getByRole("link").getAttribute("href")).toBe("/s/archive/atlas/2026/run-001.safetensors");
  expect(inside.getByText(/more than 256 values in 001 – 300, none missing/)).toBeTruthy();
});

it("counts a Filesystem's folders apart from its unmatched files, as the command does", async () => {
  const files = (count: number, allocated: number) => measure(count, count, allocated);
  const filesystem = summary({
    subtree: files(2808, 83_820_544), other_entries: files(0, 851_968), covered: files(2748, 82_722_816), outside: files(60, 245_760),
    immediate_folders: [{ name: "2026", subtree: files(2750, 83_000_000), pattern_confirmed: null }],
    rows: [{ pattern: "2026/run-{1}.csv", group: 1, matched: files(2748, 82_722_816), combination_count: null, possible_combination_count: null, fields: [counter], examples: [] }],
  });
  renderInside({ [patternsURL]: filesystem }, { kind: "filesystem" });

  // varve patterns: Outside the pattern: 60 files · 240.0 KiB, then Folders and other entries: 832.0 KiB on disk.
  expect((await screen.findByText(/^Unmatched$/)).textContent).toBe("Unmatched 240.0 KiB on disk · 60 files");
  expect(screen.getByText(/^Folders and other entries/).textContent).toBe("Folders and other entries 832.0 KiB on disk");
  // The two of them in 2026/ are not named, so their size is not taken from what is left of the folder.
  expect(screen.getByRole("link", { name: "Unmatched files" }).parentElement?.textContent).toBe("Unmatched filesunknown2 files");
});

it("says nothing of folders on disk for a Filesystem that records no space on disk", async () => {
  const files = (count: number, bytes: number) => ({ ...measure(count, bytes), allocated_bytes: null });
  renderInside({ [patternsURL]: summary({
    subtree: files(60, 6000), other_entries: { ...files(0, 0), unmeasured_entries: 4 }, covered: files(50, 5000), outside: files(10, 1000),
    immediate_folders: [{ name: "2026", subtree: files(50, 5000), pattern_confirmed: null }],
    rows: [{ pattern: "2026/run-{1}.csv", group: 1, matched: files(50, 5000), combination_count: null, possible_combination_count: null, fields: [counter], examples: [] }],
  }) }, { kind: "filesystem", sizeBasis: "logical" });

  expect((await screen.findByText(/^Unmatched$/)).textContent).toBe("Unmatched 1000 B · 10 files");
  expect(screen.queryByText(/^Folders and other entries/)).toBeNull();
});

it("names the values a range lacks, and prints the command's pattern with its escapes", async () => {
  const gap = { ...counter, min: "01", max: "30", distinct: 24, distinct_more_than: null, range_status: "incomplete" as const, missing_count: 6, missing_examples: ["06", "12", "18", "24", "29"] };
  renderInside({ [patternsURL]: summary({
    covered: measure(24, 4200000), outside: measure(0, 0),
    rows: [{ pattern: "\\{set\\}-{1}.bin", group: 1, matched: measure(24, 4200000), combination_count: null, possible_combination_count: null, fields: [gap], examples: ["{set}-01.bin"] }],
  }) });
  const row = await screen.findByRole("button", { name: /^\{set\}-/ });
  fireEvent.click(row);
  expect(screen.getByText(/24 values in 01 – 30, 6 absent from the range, e\.g\. 06, 12, 18, 24, 29/)).toBeTruthy();
  expect(screen.getByText("\\{set\\}-{01..30 · 24 values}.bin")).toBeTruthy();
});

it("keeps the known bytes when a suffix has no sizes and says which files the sum leaves out", async () => {
  const subtree = { ...measure(20, 900), unsized_files: 10 };
  const rows = [
    { pattern: "sample-{1}.bam", group: 1, matched: measure(10, 900), combination_count: null, possible_combination_count: null, fields: [counter], examples: [] },
    { pattern: "sample-{1}.bam.bai", group: 1, matched: { ...measure(10, null), unsized_files: 10 }, combination_count: null, possible_combination_count: null, fields: [counter], examples: [] },
  ];
  renderInside({ [patternsURL]: summary({ subtree, direct: subtree, covered: subtree, outside: measure(0, 0), rows }) });
  const row = await screen.findByRole("button", { name: /^sample-/ });
  expect(row.textContent).toBe("sample-001 – 300.bam.bam.bai900 B20 files");
  fireEvent.click(row);
  expect(screen.getAllByRole("listitem").map((item) => item.textContent)).toContain(".bam.baiunknown10 files");
  expect(screen.getByText("Sizes exclude 10 files with no recorded length.")).toBeTruthy();
});

it("does not call a truncated listing with zero files empty", async () => {
  const subtree = measure(0, 0);
  // The usage read saw only unread entries. The summary left more out.
  renderInside({
    [usageURL]: { ...atlasUsage, coverage: "truncated", unread_entries: 1, unread_entries_only: 1 },
    [patternsURL]: summary({ coverage: "truncated", subtree, direct: subtree, outside: subtree, abstained: true }),
  });
  expect(await screen.findByText(/The inventory is incomplete/)).toBeTruthy();
  expect(screen.getByText("No files observed.")).toBeTruthy();
  expect(screen.queryByText("No files here.")).toBeNull();
});

it("says that no pattern repeats and leads to Inside, keeping the largest files", async () => {
  const { asked } = renderInside({ [patternsURL]: folders });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect(await inside.findByText("No pattern repeats here.")).toBeTruthy();
  // Inside lists the folders and the files directly here, a registered one's description among them.
  expect(inside.getAllByRole("link").map((link) => link.getAttribute("href"))).toEqual(["/s/archive/atlas/?view=inside"]);
  expect(inside.queryByText(/directly in this folder/)).toBeNull();
  expect(inside.queryByText("Atlas results kept for the 2026 paper")).toBeNull();
  expect(asked(pathsURL)).toBe(0);
  expect(inside.getByText(/^Largest files/).textContent).toBe("Largest files: 2026/big.bin (858.3 MiB)");
  // The usage read's split of atlas/ is no part of the summary's card.
  expect(inside.queryByText(/^In registered paths below/)).toBeNull();
});

it("says how far the patterns found go where they do not sum the path up, and that every file is directly in it where none is in a folder", async () => {
  const row = { pattern: "2026/run-{1}.safetensors", group: 1, matched: measure(40, 1000000), combination_count: null, possible_combination_count: null, fields: [counter], examples: ["2026/run-001.safetensors"] };
  renderInside({ [patternsURL]: { ...folders, candidate_count: 1, covered: measure(40, 1000000), rows: [row] } });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect((await inside.findByText(/^1 pattern repeats here/)).closest("p")?.textContent).toMatch(/^1 pattern repeats here, holding \S+ of the files and \S+ of the bytes: too little to sum this folder up\.$/);
  cleanup();

  // A pattern of a few large files holds nearly all the bytes and too few of the files: the reason says which.
  renderInside({ [patternsURL]: { ...folders, candidate_count: 1, covered: measure(40, 8_000_000_000), outside_unnamed_count: 1, rows: [{ ...row, matched: measure(40, 8_000_000_000) }] } });
  const heavy = within(await screen.findByRole("region", { name: "Patterns" }));
  expect((await heavy.findByText(/^1 pattern repeats here/)).closest("p")?.textContent).toMatch(/^1 pattern repeats here, holding 12% of the files and 9\d% of the bytes: too few of the files to sum this folder up\.$/);
  expect(heavy.getByText(/1 of its files is an empty, invalid or folder-marker name\./)).toBeTruthy();
  // The pattern is shown all the same: the tab was opened for it.
  expect(heavy.getByRole("button", { name: /^run-/ })).toBeTruthy();
  cleanup();

  renderInside({ [patternsURL]: summary({ abstained: true, direct: atlasUsage.subtree }) });
  const direct = within(await screen.findByRole("region", { name: "Patterns" }));
  expect(await direct.findByText("No pattern repeats here.")).toBeTruthy();
  expect(direct.getByText(/directly in this folder/).textContent).toBe("All 322 files are directly in this folder, in no folder under it.");
});

it("says how much is in files directly in the folder where they hold more than half of it", async () => {
  // On a Bucket the files directly in the path are those in no folder listed: here all but one small folder.
  renderInside({ [patternsURL]: { ...folders, immediate_folders: [{ name: "drafts", subtree: measure(10, 3661768), pattern_confirmed: false }] } });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect(await inside.findByText(/^7\.7 GiB of its 7\.7 GiB is in files directly in this folder\./)).toBeTruthy();
});

it("folds the patterns under 1% of the path away in their folder, and says that some would read the same", async () => {
  const small = { pattern: "2026/n-{1}.txt", group: 2, matched: measure(1, 100), combination_count: null, possible_combination_count: null, fields: [counter], examples: ["2026/n-001.txt"] };
  renderInside({ [patternsURL]: { ...patternsAnswer, caps: ["ambiguous_title"], rows: [...patternsAnswer.rows, small] } });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  fireEvent.click(await inside.findByRole("button", { name: "Show 1 smaller pattern", expanded: false }));
  // One file matches, so the pattern is that file.
  expect(inside.getByRole("button", { name: /^n-/ }).textContent).toBe("n-001.txt100 B1 file");
  fireEvent.click(inside.getByRole("button", { name: "Hide 1 smaller pattern", expanded: true }));
  expect(inside.queryByRole("button", { name: /^n-/ })).toBeNull();
  expect(inside.getByText("Some patterns would read the same. At most one of those patterns was considered for display.")).toBeTruthy();
});

it("shows no patterns of a path with more files than a summary reads, and leads to Inside, under varve du", async () => {
  const many = measure(5003071, 63000000000000);
  const answer = { ...atlasUsage, subtree: many, children: [usageChild("atlas/work/", "prefix", measure(5000000, 62000000000000)), usageChild("atlas/small/", "prefix", measure(3000, 1000))] };
  // The server refuses such a path before reading, where it stored no patterns.
  renderInside({ [usageURL]: answer, [patternsURL]: new Failure(422, "PATH_PATTERNS_READ_LIMIT", "too many", { limit_entries: 1000000, entries_read: 0, file_count: 5003071 }) });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect((await inside.findByText(/more than the 1,000,000 entries Varve reads/)).closest("p")?.textContent).toBe("This folder holds more than the 1,000,000 entries Varve reads to find patterns, so it does not look for them. Open a folder to see its patterns. See what it holds on Inside");
  expect(inside.getByText("varve du archive:atlas/")).toBeTruthy();
  expect(inside.queryByRole("table")).toBeNull();
});

it("says so where reading the path took too long, and leads to Inside", async () => {
  renderInside({ [patternsURL]: new Failure(422, "PATH_PATTERNS_TIME_LIMIT", "took too long", { limit_seconds: 30, entries_read: 400000 }) });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect((await inside.findByText(/^Reading this folder took longer/)).textContent).toBe("Reading this folder took longer than 30 seconds, so no patterns are shown. See what it holds on Inside");
  expect(inside.queryByRole("table")).toBeNull();
  // What the registered paths below hold is still said: the usage read answered.
  expect(inside.getByText(/^In registered paths below/)).toBeTruthy();
});

it("says the inventory in use does not cover the path", async () => {
  const refusal = new Failure(409, "INVENTORY_NOT_USABLE", "outside", { reason: "outside_prefix", storage_id: archive.id, inventory_id: atlasUsage.inventory_id, scope_prefix: "other/" });
  renderInside({ [usageURL]: refusal });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect((await inside.findByText(/this path is outside it/)).textContent).toBe("The inventory in use covers archive:other/ only, and this path is outside it.");
});

it("says so where the server looks for no patterns, and leads to Inside", async () => {
  const { asked } = renderInside({ [patternsURL]: patternsAnswer }, { features: [] });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect((await inside.findByText(/^This server does not look for patterns\./)).textContent).toBe("This server does not look for patterns. See what it holds on Inside");
  expect(inside.queryByRole("table")).toBeNull();
  expect(asked(patternsURL)).toBe(0);
});

it("is always open: it has no toggle, and reads its answer as it is shown", async () => {
  const { asked } = renderInside({ [patternsURL]: folders });

  expect(await screen.findByText("No pattern repeats here.")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Patterns" })).toBeNull();
  expect([asked(usageURL), asked(patternsURL)]).toEqual([1, 1]);
});

it("splits a path's files between the registered paths below it and the rest only where the usage read says so", () => {
  // Not registered: the files no registered path holds.
  expect(ownSplit(atlasUsage, false, false)).toEqual({ below: { files: 310, bytes: 8246337208 }, here: { files: 12, bytes: 3662792 } });
  // Registered and named among the read's registered paths: its own figure.
  const named = { ...atlasUsage, registered: [{ path: "atlas/", description: null, own: measure(22, 4200000), subtree: atlasUsage.subtree }, ...atlasUsage.registered] };
  expect(ownSplit(named, false, true)).toEqual({ below: { files: 300, bytes: 8245800000 }, here: { files: 22, bytes: 4200000 } });
  // Registered and not named: the read does not say.
  expect(ownSplit(atlasUsage, false, true)).toBeUndefined();
  // Nothing registered below: nothing to split.
  expect(ownSplit({ ...atlasUsage, registered: [], unregistered: atlasUsage.subtree }, false, false)).toBeUndefined();
});

it("keeps unknown sizes distinct from zero on either side of a Bucket's registered paths", () => {
  const usage = { ...atlasUsage, subtree: { ...measure(3, 800), unsized_files: 2 } };
  const unknown = { ...measure(2, null), unsized_files: 2 };
  expect(ownSplit({ ...usage, unregistered: measure(1, 800) }, false, false)?.below).toEqual({ files: 2, bytes: null });
  expect(ownSplit({ ...usage, unregistered: unknown }, false, false)?.below).toEqual({ files: 1, bytes: 800 });
  expect(ownSplit({ ...usage, subtree: measure(3, 800), unregistered: measure(1, 800) }, false, false)?.below).toEqual({ files: 2, bytes: 0 });
  // Above an imported prefix the listing bounds neither size, even with recorded lengths.
  expect(ownSplit({ ...usage, coverage: "truncated", subtree: measure(3, null), unregistered: measure(1, null) }, false, false)?.below).toEqual({ files: 2, bytes: null });
  expect(ownSplit({ ...usage, unregistered: measure(null, null) }, false, false)).toBeUndefined();
});

// A refresh can move files between a path and the registered paths below it and keep the
// inventory ID, the listing's time and every total. Neither read says which version it is of.
it("shows no ownership split under a summary, even of the same totals with other ownership", async () => {
  const moved = { ...atlasUsage, unregistered: measure(300, 8245800000) };
  renderInside({ [usageURL]: moved, [patternsURL]: patternsAnswer });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));
  expect(await inside.findByText(/^1 pattern matches/)).toBeTruthy();
  expect(moved.subtree).toEqual(atlasUsage.subtree);
  expect(inside.queryByText(/^In registered paths below/)).toBeNull();
});

it("shows a summary that answered though the usage read failed, and waits for one of the inventory the usage counts", async () => {
  renderInside({ [usageURL]: new Failure(500, "INTERNAL", "the usage read failed"), [patternsURL]: patternsAnswer });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));
  expect(await inside.findByText(/^1 pattern matches/)).toBeTruthy();
  expect(inside.queryByText(/the usage read failed/)).toBeNull();
  cleanup();

  // A summary read through another inventory is not shown beside this one's figures.
  renderInside({ [patternsURL]: { ...patternsAnswer, inventory_id: "inv_00000000000000000000" } });
  const other = within(await screen.findByRole("region", { name: "Patterns" }));
  await other.findByText("varve patterns archive:atlas/");
  expect(other.queryByText(/^1 pattern matches/)).toBeNull();
  expect(other.getByRole("status", { name: "Reading what is inside" })).toBeTruthy();
});

it("says a summary read too many entries in the limit's own figure, and offers Try again for a failure", async () => {
  renderInside({ [patternsURL]: new Failure(422, "PATH_PATTERNS_READ_LIMIT", "too many entries", { limit_entries: 1000000, entries_read: 1000000 }) });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));
  // The folder counts 322 files: the limit is on entries read, and the sentence claims nothing of the files.
  expect((await inside.findByText(/entries Varve reads/)).closest("p")?.textContent).toBe("This folder holds more than the 1,000,000 entries Varve reads to find patterns, so it does not look for them. Open a folder to see its patterns. See what it holds on Inside");
  expect(inside.getByText("varve du archive:atlas/")).toBeTruthy();
  cleanup();

  renderInside({ [patternsURL]: new Failure(500, "INTERNAL", "the summary failed") });
  const failed = within(await screen.findByRole("region", { name: "Patterns" }));
  expect(await failed.findByText("the summary failed")).toBeTruthy();
  expect(failed.getByRole("button", { name: "Try again" })).toBeTruthy();
});

it("says a storage's root holds more files than Varve reads to find patterns, and leads to its folders", async () => {
  const many = { ...atlasUsage, path: "", subtree: measure(5003071, 63000000000000) };
  renderInside({ [usageURL]: many, [patternsURL]: new Failure(422, "PATH_PATTERNS_READ_LIMIT", "too many", { limit_entries: 1000000, entries_read: 0, file_count: 5003071 }) }, { path: "" });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect(await inside.findByText("varve du archive:")).toBeTruthy();
  expect(inside.getByText(/^This storage holds more files than Varve reads to find patterns\./)).toBeTruthy();
  expect(inside.getByRole("link", { name: "See what it holds on Inside" }).getAttribute("href")).toBe("/s/archive?view=inside");
});

it("shows an estimate as one: shares of the files, no sizes, no verdict, and the command that counts", async () => {
  const uncounted = { file_count: null, size_bytes: null, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0 };
  const estimate = summary({
    algorithm_version: "sample-estimate-1", abstained: null, covered: uncounted, outside: uncounted, descriptors: uncounted,
    estimate: { eligible_file_count: 320, largest_file_count: 32, uniform_sample_size: 224, covered_file_share: 0.9375 },
    rows: [{ pattern: "2026/run-{1}.safetensors", group: 1, matched: uncounted, combination_count: null, possible_combination_count: null, estimated_file_share: 0.9375, fields: [{ ...counter, min: null, max: null, distinct_more_than: null, range_status: null, missing_count: null, top_values: [] }], examples: ["2026/run-001.safetensors"] }],
  });
  renderInside({ [patternsURL]: estimate });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect((await inside.findByText(/^1 pattern matches an estimated/)).textContent).toBe("1 pattern matches an estimated ~94% of the 322 files");
  expect(inside.getByText("Based on 256 sampled names. How much of the size they match is not known.")).toBeTruthy();
  expect(inside.getByRole("button", { name: /^run-/ }).textContent).toBe("run-number.safetensors~94% of the files");
  expect(inside.getByRole("button", { name: `Copy command: varve inventory analyze ${archive.slug} --pattern-counts fresh`, hidden: true })).toBeTruthy();
  expect(inside.queryByText(/GiB/)).toBeNull();
  cleanup();

  // A read-only server counts nothing: it offers no count.
  renderInside({ [patternsURL]: estimate }, { readOnly: true });
  const readOnly = within(await screen.findByRole("region", { name: "Patterns" }));
  expect(await readOnly.findByText(/^Based on 256 sampled names/)).toBeTruthy();
  expect(readOnly.queryByText("Get exact counts")).toBeNull();
});

it("shows a counted summary the record stored for a path over a million files, under the patterns command", async () => {
  const big = { ...atlasUsage, subtree: { ...atlasUsage.subtree, file_count: 1_500_000 } };
  renderInside({ [usageURL]: big, [patternsURL]: { ...patternsAnswer, subtree: big.subtree } }, { selfRegistered: true, stored: true });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect(await inside.findByText(/1 pattern repeats here/)).toBeTruthy();
  expect(inside.getByText("varve patterns archive:atlas/")).toBeTruthy();
  expect(inside.queryByText(/more than the 1,000,000/)).toBeNull();
});

it("says that another release found the stored patterns, and names the command that finds them again only where the server can write", async () => {
  const command = `varve inventory analyze ${archive.slug} --pattern-counts fresh`;
  renderInside({ [patternsURL]: { ...patternsAnswer, outdated_algorithm: true } });
  expect((await screen.findByText(/^Another release of Varve found these patterns/)).textContent).toBe(`Another release of Varve found these patterns; this one may find others. Running ${command} finds them again.`);
  cleanup();

  renderInside({ [patternsURL]: { ...patternsAnswer, outdated_algorithm: true } }, { readOnly: true });
  expect((await screen.findByText(/^Another release of Varve found these patterns/)).textContent).toBe("Another release of Varve found these patterns; this one may find others.");
  cleanup();

  renderInside({ [patternsURL]: patternsAnswer });
  expect(await screen.findByText(/^1 pattern matches/)).toBeTruthy();
  expect(screen.queryByText(/^Another release/)).toBeNull();
});

/** largeFolder is the server's answer for a folder of a Bucket it does not read on request: its count, and why no patterns are stored. */
function largeFolder(reason: string, fileCount: number) {
  return new Failure(422, "PATH_PATTERNS_READ_LIMIT", "too many objects", { entries_read: 0, limit_entries: 1000000, reason, file_count: fileCount });
}

/** readLarge answers the default summary with refused and the one with read_large with answer, counting each. */
function readLarge(refused: Failure, answer: unknown) {
  return (request: string) => new URL(request, "http://varve.test").searchParams.get("read_large") === "true" ? answer : refused;
}

it("says in one line that a large folder is not described on the spot, reads nothing more, and offers Read anyway and what keeps its patterns ready", async () => {
  const { asked } = renderInside({ [patternsURL]: largeFolder("not_registered", 2345678) });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  // A count of a truncated inventory registers no folder by its objects: registering it is the way then.
  expect((await inside.findByText(/too many to describe on the spot/)).textContent).toBe(`This folder holds 2,345,678 objects, too many to describe on the spot. Running varve inventory analyze ${archive.slug} keeps its patterns ready. If they are still not stored, register it with varve register archive:atlas/ and analyze again.`);
  expect(inside.getByRole("button", { name: "Read anyway (up to 30 seconds)" })).toBeTruthy();
  expect(inside.getByText("varve patterns archive:atlas/")).toBeTruthy();
  expect(inside.queryByRole("status")).toBeNull();
  expect(asked(patternsURL)).toBe(1);
  cleanup();

  renderInside({ [patternsURL]: largeFolder("not_analyzed", 2345678) }, { selfRegistered: true, stored: true });
  const registered = within(await screen.findByRole("region", { name: "Patterns" }));
  expect((await registered.findByText(/too many to describe on the spot/)).textContent).toBe(`This folder holds 2,345,678 objects, too many to describe on the spot. Running varve inventory analyze ${archive.slug} keeps its patterns ready.`);
  cleanup();

  // A read-only server counts nothing: it offers no count.
  renderInside({ [patternsURL]: largeFolder("not_registered", 2345678) }, { readOnly: true });
  const readOnly = within(await screen.findByRole("region", { name: "Patterns" }));
  expect((await readOnly.findByText(/too many to describe on the spot/)).textContent).toBe("This folder holds 2,345,678 objects, too many to describe on the spot.");
  cleanup();

  // Under a listing of one prefix no inventory analysis stores patterns: nothing keeps them ready.
  renderInside({ [patternsURL]: largeFolder("prefix_listing", 2345678) });
  const prefix = within(await screen.findByRole("region", { name: "Patterns" }));
  expect((await prefix.findByText(/too many to describe on the spot/)).textContent).toBe("This folder holds 2,345,678 objects, too many to describe on the spot.");
});

it("reads a large folder once Read anyway is pressed, and shows its patterns under the command that prints them", async () => {
  const { asked } = renderInside({ [patternsURL]: readLarge(largeFolder("not_registered", 2345678), patternsAnswer) });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect(inside.getByRole("status", { name: "Reading what is inside" }).textContent).toContain("for up to 30 seconds");
  expect((await inside.findByText(/^1 pattern matches/)).textContent).toBe("1 pattern matches >99% of the size and 93% of the files");
  expect(inside.getByRole("button", { name: "Copy command: varve patterns archive:atlas/ --read-large" })).toBeTruthy();
  expect(inside.queryByText(/lower bound/)).toBeNull();
  expect(asked(patternsURL)).toBe(2);
});

it("says a read that stopped early is of the first objects by name, and shows what it found", async () => {
  const stopped = { ...patternsAnswer, coverage: "truncated" as const, read_stopped: { limit_seconds: 30, file_count: 2345678 } };
  const whole = { ...atlasUsage, subtree: measure(2345678, 10000000000), unregistered: measure(2345368, 1753662792) };
  renderInside({ [patternsURL]: readLarge(largeFolder("not_registered", 2345678), stopped), [usageURL]: whole }, { stored: true });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect((await inside.findByText(/^Stopped reading early/)).textContent).toBe("Stopped reading early to answer within 30 seconds: what follows is of the first 322 of 2,345,678 objects by name, so every count and size is a lower bound.");
  expect(inside.getByText(/^1 pattern matches/)).toBeTruthy();
  expect(inside.queryByText(/The inventory is incomplete/)).toBeNull();
  expect(inside.queryByText(/^In registered paths below/)).toBeNull();
});

it("says a read that ran out of its time found no pattern, with what it read", async () => {
  const timeLimit = new Failure(422, "PATH_PATTERNS_TIME_LIMIT", "took too long", { limit_seconds: 30, entries_read: 21000000 });
  renderInside({ [patternsURL]: readLarge(largeFolder("not_registered", 2345678), timeLimit) });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect((await inside.findByText(/^Gave up reading/)).textContent).toBe(`Gave up reading after 30 seconds, having read 21,000,000 objects, before any pattern was found. Running varve inventory analyze ${archive.slug} keeps its patterns ready. If they are still not stored, register it with varve register archive:atlas/ and analyze again.`);
  expect(inside.queryByRole("button", { name: "Read anyway (up to 30 seconds)" })).toBeNull();
});

it("says the same of a Bucket's root, under the patterns command, with Read anyway", async () => {
  const root = { ...atlasUsage, path: "", subtree: measure(5003071, 63000000000000) };
  renderInside({ [usageURL]: root, [patternsURL]: largeFolder("not_analyzed", 5003071) }, { path: "" });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  expect((await inside.findByText(/too many to describe on the spot/)).textContent).toBe(`This Bucket holds 5,003,071 objects, too many to describe on the spot. Running varve inventory analyze ${archive.slug} keeps its patterns ready.`);
  expect(inside.getByRole("button", { name: "Read anyway (up to 30 seconds)" })).toBeTruthy();
  expect(inside.getByRole("button", { name: "Copy command: varve patterns archive:" })).toBeTruthy();
});

it("dates a read asked for with Read anyway by its inventory, though the folder has no stored totals", async () => {
  const withoutStoredTotals = new Failure(422, "USAGE_READ_LIMIT", "no stored totals", { reason: "not_registered", file_count: 2345678, file_count_exact: true, limit_files: 1000000 });
  renderInside({ [usageURL]: withoutStoredTotals, [patternsURL]: readLarge(largeFolder("not_registered", 2345678), patternsAnswer) });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect(await inside.findByText(/^1 pattern matches/)).toBeTruthy();
  expect(inside.getByText(/^inventory of/)).toBeTruthy();
});

it("says a stopped read is of the first objects where their count is not known and no pattern sums them up", async () => {
  const stopped = { ...folders, coverage: "truncated" as const, read_stopped: { limit_seconds: 30, file_count: null } };
  renderInside({ [patternsURL]: readLarge(largeFolder("not_registered", 2345678), stopped) });
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect((await inside.findByText(/^Stopped reading early/)).textContent).toBe("Stopped reading early to answer within 30 seconds: what follows is of the first 322 objects by name, so every count and size is a lower bound.");
  expect(inside.getByText(/No pattern repeats here/)).toBeTruthy();
});

it("asks Read anyway of one inventory: once another is in use, it is offered again and not read on its own", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const asked: string[] = [];
  fakeAPI({
    [usageURL]: atlasUsage, [pathsURL]: registeredBelow,
    [patternsURL]: (url: URL) => {
      asked.push(url.searchParams.get("read_large") ?? "");
      return url.searchParams.get("read_large") === "true" ? patternsAnswer : largeFolder("not_registered", 2345678);
    },
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features: ["path-patterns"] } });
  function Switching() {
    const [inventoryID, setInventoryID] = useState(atlasUsage.inventory_id);
    return <>
      <button onClick={() => setInventoryID("inv_00000000000000000001")} type="button">Another inventory</button>
      <Card inventoryID={inventoryID} offered path="atlas/" selfRegistered={false} />
    </>;
  }
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}><Switching /></QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect(await inside.findByText(/^1 pattern matches/)).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Another inventory" }));
  expect(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" })).toBeTruthy();
  expect(asked.filter((value) => value === "true")).toHaveLength(1);
});

it.each([
  { name: "how much the patterns match and where most of the rest is", answer: patternsAnswer, text: "1 pattern matches >99% of the size · 3.5 MiB unmatched in drafts/" },
  { name: "the pattern itself where every file fits it", answer: summary({ covered: atlasUsage.subtree, outside: measure(0, 0), rows: [{ ...patternsAnswer.rows[0], matched: atlasUsage.subtree }] }), text: "Every file is named run-001 – 300.safetensors" },
  { name: "nothing where no pattern sums the folder up", answer: folders, text: undefined },
])("says on Inside, in one line that opens the tab, $name", async ({ answer, text }) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const root = createRootRoute({ component: () => <main><PatternsLine href="/s/archive/atlas/?view=patterns" onDisk={false} pending={false} summary={answer} /></main> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  await screen.findByRole("main");
  const line = screen.queryByRole("link");
  expect(line?.textContent).toBe(text);
  if (line) expect(line.getAttribute("href")).toBe("/s/archive/atlas/?view=patterns");
});
