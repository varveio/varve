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
import { pathPatternsQuery, ownSplit, WhatsInside } from "./WhatsInside";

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
    subtree: atlasUsage.subtree, direct: measure(2, 1024), covered: measure(0, 0), outside: atlasUsage.subtree, outside_unnamed_count: 0,
    outside_examples: [], descriptors: measure(0, 0), descriptor_files: [], immediate_folders: [], uncovered_branches: [], largest_files: [], rows: [],
    ...extra,
  };
}

const counter = { placeholder: 1, name: null, type: "counter" as const, min: "001", max: "300", values: null, same_as_field: null, distinct: null, distinct_more_than: 256, range_status: "complete" as const, missing_count: 0, fixed_width: 3, calendar_timestamp: false, top_values: [{ value: "001", file_count: 1 }] };

const patternsAnswer = summary({
  covered: measure(300, 8245800000), outside: measure(22, 4200000),
  rows: [{ pattern: "2026/run-{1}.safetensors", group: 1, matched: measure(300, 8245800000), fields: [counter], examples: ["2026/run-001.safetensors"] }],
  uncovered_branches: [{ name: "drafts", subtree: measure(10, 3661768), covered: measure(0, 0), unexplained_bytes: 3661768 }],
});

const folders = summary({
  abstained: true,
  immediate_folders: [{ name: "2026", subtree: measure(310, 8246337208), pattern_confirmed: true }, { name: "drafts", subtree: measure(10, 3661768), pattern_confirmed: false }],
  largest_files: [{ path: "2026/big.bin", size_bytes: 900000000, allocated_bytes: null }],
});

/** registeredBelow is the registered layer under atlas/: its 2026/ folder, with a description. The list under the card reads it; the card does not. */
const registeredBelow = page([{ ...archiveRoot, path: "atlas/2026/", description: "Atlas results kept for the 2026 paper" }]);

/** Card reads what the page reads for the card: the usage and, where the server looks for patterns, the summary. */
function Card({ inventoryID = atlasUsage.inventory_id, offered, path = "atlas/", selfRegistered, stored = false }: { inventoryID?: string; offered: boolean; path?: string; selfRegistered: boolean; stored?: boolean }) {
  const usage = useQuery(pageQuery(archive.id, path));
  // The page asks a registered path for its stored patterns at any size.
  const patterns = useQuery({ ...pathPatternsQuery(archive.id, path, inventoryID), enabled: offered && (stored || !isBigOverview(usage.data)) });
  return <WhatsInside inventoryID={inventoryID} kind="bucket" offered={offered} patterns={patterns} relativePath={path} resource={{ id: archive.id, slug: archive.slug }} selfRegistered={selfRegistered} usage={usage} />;
}

function renderInside(answers: Record<string, unknown>, { features = ["path-patterns"], path, readOnly = false, selfRegistered = false, stored = false }: { features?: string[]; path?: string; readOnly?: boolean; selfRegistered?: boolean; stored?: boolean } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const api = fakeAPI({ [usageURL]: atlasUsage, [pathsURL]: registeredBelow, ...answers });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features, read_only: readOnly } });
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}>
    <Card offered={features.includes("path-patterns")} path={path} selfRegistered={selfRegistered} stored={stored} />
  </QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  return { asked: (url: string) => api.fetcher.mock.calls.filter(([request]) => String(request).startsWith(url)).length };
}

it("shows the patterns as the command prints them, under the command, and opens a pattern on its values and examples", async () => {
  renderInside({ [patternsURL]: patternsAnswer });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect(inside.getByRole("status", { name: "Reading what is inside" })).toBeTruthy();
  expect((await inside.findByText(/1 pattern holds 300 files/)).closest("p")?.textContent).toBe("1 pattern holds 300 files (93%) · 7.7 GiB (>99%) · from 320 sampled names");
  expect(inside.getByText("varve summary archive:atlas/")).toBeTruthy();
  expect(inside.getByRole("button", { name: /^Copy command: varve summary/ })).toBeTruthy();
  expect(inside.getAllByRole("columnheader").map((cell) => cell.textContent)).toEqual(["Files", "Size", "Pattern"]);
  expect(inside.getAllByRole("row")[1].textContent).toBe("3007.7 GiB2026/run-{001..300}.safetensors");
  expect(inside.getByText("{001..300}").className).toContain("inside-brace");
  // Collapsed, the card ends at its patterns: what is outside them is behind the button.
  expect(inside.queryByText(/^Outside the pattern/)).toBeNull();
  fireEvent.click(inside.getByRole("button", { name: "Show more", expanded: false }));
  // What is outside names the folder that holds the most of it, a link into that folder.
  expect(inside.getByText(/^Outside the pattern/).textContent).toBe("Outside the pattern: 22 files · 4.0 MiB · largest share in drafts/ (3.5 MiB)");
  expect(inside.getByRole("link", { name: "drafts/" }).getAttribute("href")).toMatch(/^\/s\/archive\/atlas\/drafts\/?$/);
  // The example is a file of the first pattern and is said to be, before what is outside every pattern.
  const example = inside.getByText(/^The first pattern holds, for example,/);
  expect(example.textContent).toBe("The first pattern holds, for example, 2026/run-001.safetensors");
  expect(example.compareDocumentPosition(inside.getByText(/^Outside the pattern/)) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

  fireEvent.click(inside.getByRole("button", { name: "2026/run-{001..300}.safetensors", expanded: false }));
  expect(within(inside.getByRole("list", { name: "Example files" })).getByText("2026/run-001.safetensors")).toBeTruthy();
  expect(inside.getByText(/more than 256 values, 001..300, none missing/)).toBeTruthy();
});

it("keeps the known bytes when a suffix has no sizes and says which files the sum leaves out", async () => {
  const subtree = { ...measure(20, 900), unsized_files: 10 };
  const rows = [
    { pattern: "sample-{1}.bam", group: 1, matched: measure(10, 900), fields: [counter], examples: [] },
    { pattern: "sample-{1}.bam.bai", group: 1, matched: { ...measure(10, null), unsized_files: 10 }, fields: [counter], examples: [] },
  ];
  renderInside({ [patternsURL]: summary({ subtree, direct: subtree, covered: subtree, outside: measure(0, 0), rows }) });
  const table = within(await screen.findByRole("table", { name: "Patterns" }));
  expect(table.getByRole("cell", { name: "900 B" })).toBeTruthy();
  expect(table.getByRole("row", { name: /\.bam\.bai 10 files · unknown/ })).toBeTruthy();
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

it("says that no pattern repeats and leaves the folders and the files directly here to the list below it, keeping the largest files", async () => {
  const { asked } = renderInside({ [patternsURL]: folders });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText("No pattern repeats here.")).closest("p")?.textContent).toBe("No pattern repeats here. Its folders and files are listed below.");
  // The list under the card shows the folders and the files directly here, a registered one's description among them.
  expect(inside.queryByRole("table")).toBeNull();
  expect(inside.queryByRole("link")).toBeNull();
  expect(inside.queryByText(/directly in this folder/)).toBeNull();
  expect(inside.queryByText("Atlas results kept for the 2026 paper")).toBeNull();
  expect(asked(pathsURL)).toBe(0);
  expect(inside.getByText(/^Largest files/).textContent).toBe("Largest files: 2026/big.bin (858.3 MiB)");
  // The usage read's split of atlas/ is no part of the summary's card.
  expect(inside.queryByText(/^In registered paths below/)).toBeNull();
});

it("says how far the patterns found go where they do not sum the path up, and that every file is directly in it where none is in a folder", async () => {
  const row = { pattern: "2026/run-{1}.safetensors", group: 1, matched: measure(40, 1000000), fields: [counter], examples: ["2026/run-001.safetensors"] };
  renderInside({ [patternsURL]: { ...folders, candidate_count: 1, covered: measure(40, 1000000), rows: [row] } });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/^1 pattern repeats here/)).closest("p")?.textContent).toMatch(/^1 pattern repeats here, holding \S+ of the files and \S+ of the bytes: too little to sum this folder up\. Its folders and files are listed below\.$/);
  cleanup();

  // A pattern of a few large files holds nearly all the bytes and too few of the files: the reason says which.
  renderInside({ [patternsURL]: { ...folders, candidate_count: 1, covered: measure(40, 8_000_000_000), outside_unnamed_count: 1, rows: [{ ...row, matched: measure(40, 8_000_000_000) }] } });
  const heavy = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect((await heavy.findByText(/^1 pattern repeats here/)).closest("p")?.textContent).toMatch(/^1 pattern repeats here, holding 12% of the files and 9\d% of the bytes: too few of the files to sum this folder up\. Its folders and files are listed below\. 1 of its files is an empty, invalid or folder-marker name\.$/);
  cleanup();

  renderInside({ [patternsURL]: summary({ abstained: true, direct: atlasUsage.subtree }) });
  const direct = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect((await direct.findByText("No pattern repeats here.")).closest("p")?.textContent).toBe("No pattern repeats here. Its files are listed below.");
  expect(direct.getByText(/directly in this folder/).textContent).toBe("All 322 files are directly in this folder, in no folder under it.");
});

it("says how much is in files directly in the folder where they hold more than half of it", async () => {
  // On a Bucket the files directly in the path are those in no folder listed: here all but one small folder.
  renderInside({ [patternsURL]: { ...folders, immediate_folders: [{ name: "drafts", subtree: measure(10, 3661768), pattern_confirmed: false }] } });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText("No pattern repeats here.")).closest("p")?.textContent).toBe("No pattern repeats here. 7.7 GiB of its 7.7 GiB is in files directly in this folder.");
});

it("keeps the three largest patterns when collapsed, in the order the command prints, and folds everything back with one control", async () => {
  const row = (name: string, files: number, bytes: number, group: number) => ({ pattern: `${name}/f-{1}.${name}`, group, matched: measure(files, bytes), fields: [counter], examples: [`${name}/f-001.${name}`] });
  // As the answer orders them, by files; the bytes are in the fourth.
  const rows = [row("log", 100, 1_000_000, 1), row("idx", 80, 1_000_000, 2), row("tmp", 60, 1_000_000, 3), row("bam", 40, 8_000_000_000, 4), row("vcf", 30, 200_000_000, 5), row("txt", 1, 100, 6)];
  renderInside({ [patternsURL]: { ...patternsAnswer, covered: measure(311, 8_203_000_100), outside: measure(11, 4_200_000), rows } });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  const shownPatterns = () => inside.getAllByRole("row").slice(1).map((line) => line.textContent!.replace(/^.*?(?=[a-z]+\/f-)/, ""));

  const more = await inside.findByRole("button", { name: "Show 2 more patterns", expanded: false });
  // The two that hold the bytes and the largest of the rest, where the command prints them.
  expect(shownPatterns()).toEqual(["log/f-{001..300}.log", "bam/f-{001..300}.bam", "vcf/f-{001..300}.vcf"]);
  expect(inside.getByText(/the 3 largest shown/)).toBeTruthy();

  fireEvent.click(more);
  expect(shownPatterns()).toEqual(["log/f-{001..300}.log", "idx/f-{001..300}.idx", "tmp/f-{001..300}.tmp", "bam/f-{001..300}.bam", "vcf/f-{001..300}.vcf"]);
  expect(inside.queryByText(/the 3 largest shown/)).toBeNull();
  fireEvent.click(inside.getByRole("button", { name: "show them", expanded: false }));
  expect(shownPatterns()).toHaveLength(6);
  // The one control is still there with the smaller patterns open, and folds them back too.
  fireEvent.click(inside.getByRole("button", { name: "Show less", expanded: true }));
  expect(shownPatterns()).toHaveLength(3);
  expect(inside.queryByRole("button", { name: "hide them" })).toBeNull();
  fireEvent.click(inside.getByRole("button", { name: "Show 2 more patterns" }));
  expect(shownPatterns()).toHaveLength(5);
  expect(inside.getByRole("button", { name: "show them", expanded: false })).toBeTruthy();
});

it("says that some patterns would read the same only as a footnote of the smaller patterns, once they are shown", async () => {
  const small = { pattern: "notes/n-{1}.txt", group: 2, matched: measure(1, 100), fields: [counter], examples: ["notes/n-001.txt"] };
  renderInside({ [patternsURL]: { ...patternsAnswer, caps: ["ambiguous_title"], rows: [...patternsAnswer.rows, small] } });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  const sentence = "Some patterns would read the same. At most one of those patterns was considered for display.";

  // As the command says it with --all alone: nothing of it stands on the card as it opens.
  fireEvent.click(await inside.findByRole("button", { name: /^Show .*more/, expanded: false }));
  const show = await inside.findByRole("button", { name: "show them", expanded: false });
  expect(inside.queryByText(sentence)).toBeNull();
  fireEvent.click(show);
  expect(inside.getByText(sentence).className).toBe("inside-footnote");
  fireEvent.click(inside.getByRole("button", { name: "hide them" }));
  expect(inside.queryByText(sentence)).toBeNull();
});

it("shows no patterns of a path with more files than a summary reads, and leaves its folders to the list, under varve du", async () => {
  const many = measure(5003071, 63000000000000);
  const answer = { ...atlasUsage, subtree: many, children: [usageChild("atlas/work/", "prefix", measure(5000000, 62000000000000)), usageChild("atlas/small/", "prefix", measure(3000, 1000))] };
  // The server refuses such a path before reading, where it stored no patterns.
  renderInside({ [usageURL]: answer, [patternsURL]: new Failure(422, "PATH_PATTERNS_READ_LIMIT", "too many", { limit_entries: 1000000, entries_read: 0, file_count: 5003071 }) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/more than the 1,000,000 entries a summary reads/)).closest("p")?.textContent).toBe("This folder holds more than the 1,000,000 entries a summary reads, so no patterns are looked for. Open a folder to see its patterns. Its folders are listed below.");
  expect(inside.getByText("varve du archive:atlas/")).toBeTruthy();
  expect(inside.queryByRole("table")).toBeNull();
});

it("says so where reading the path took too long, and leaves the folders to the list", async () => {
  renderInside({ [patternsURL]: new Failure(422, "PATH_PATTERNS_TIME_LIMIT", "took too long", { limit_seconds: 30, entries_read: 400000 }) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/^Reading this folder took longer/)).textContent).toBe("Reading this folder took longer than 30 seconds, so no patterns are shown. Its folders are listed below.");
  expect(inside.queryByRole("table")).toBeNull();
  // What the registered paths below hold is still said: the usage read answered.
  expect(inside.getByText(/^In registered paths below/)).toBeTruthy();
});

it("says the inventory in use does not cover the path", async () => {
  const refusal = new Failure(409, "INVENTORY_NOT_USABLE", "outside", { reason: "outside_prefix", storage_id: archive.id, inventory_id: atlasUsage.inventory_id, scope_prefix: "other/" });
  renderInside({ [usageURL]: refusal });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/this path is outside it/)).textContent).toBe("The inventory in use covers archive:other/ only, and this path is outside it.");
});

it("says so where the server looks for no patterns, and leaves the folders to the list", async () => {
  const { asked } = renderInside({ [patternsURL]: patternsAnswer }, { features: [] });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/^This server does not look for patterns\./)).textContent).toBe("This server does not look for patterns. Its folders are listed below.");
  expect(inside.queryByRole("table")).toBeNull();
  expect(asked(patternsURL)).toBe(0);
});

it("is always open: it has no toggle, and reads its answer as it is shown", async () => {
  const { asked } = renderInside({ [patternsURL]: folders });

  expect(await screen.findByText("No pattern repeats here.")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "What’s inside" })).toBeNull();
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
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect(await inside.findByText(/1 pattern holds 300 files/)).toBeTruthy();
  expect(moved.subtree).toEqual(atlasUsage.subtree);
  expect(inside.queryByText(/^In registered paths below/)).toBeNull();
});

it("shows a summary that answered though the usage read failed, and waits for one of the inventory the usage counts", async () => {
  renderInside({ [usageURL]: new Failure(500, "INTERNAL", "the usage read failed"), [patternsURL]: patternsAnswer });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect(await inside.findByText(/1 pattern holds 300 files/)).toBeTruthy();
  expect(inside.queryByText(/the usage read failed/)).toBeNull();
  cleanup();

  // A summary read through another inventory is not shown beside this one's figures.
  renderInside({ [patternsURL]: { ...patternsAnswer, inventory_id: "inv_00000000000000000000" } });
  const other = within(await screen.findByRole("region", { name: "What’s inside" }));
  await other.findByText("varve summary archive:atlas/");
  expect(other.queryByText(/1 pattern holds/)).toBeNull();
  expect(other.getByRole("status", { name: "Reading what is inside" })).toBeTruthy();
});

it("says a summary read too many entries in the limit's own figure, and offers Try again for a failure", async () => {
  renderInside({ [patternsURL]: new Failure(422, "PATH_PATTERNS_READ_LIMIT", "too many entries", { limit_entries: 1000000, entries_read: 1000000 }) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  // The folder counts 322 files: the limit is on entries read, and the sentence claims nothing of the files.
  expect((await inside.findByText(/entries a summary reads/)).closest("p")?.textContent).toBe("This folder holds more than the 1,000,000 entries a summary reads, so no patterns are looked for. Open a folder to see its patterns. Its folders are listed below.");
  expect(inside.getByText("varve du archive:atlas/")).toBeTruthy();
  cleanup();

  renderInside({ [patternsURL]: new Failure(500, "INTERNAL", "the summary failed") });
  const failed = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect(await failed.findByText("the summary failed")).toBeTruthy();
  expect(failed.getByRole("button", { name: "Try again" })).toBeTruthy();
});

it("says nothing at a storage's root with more files than a summary reads: the command over the list is the whole card", async () => {
  const many = { ...atlasUsage, path: "", subtree: measure(5003071, 63000000000000) };
  renderInside({ [usageURL]: many, [patternsURL]: new Failure(422, "PATH_PATTERNS_READ_LIMIT", "too many", { limit_entries: 1000000, entries_read: 0, file_count: 5003071 }) }, { path: "" });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect(await inside.findByText("varve du archive:")).toBeTruthy();
  expect(inside.queryByText(/a summary reads/)).toBeNull();
  expect(inside.queryByText(/listed below/)).toBeNull();
});

it("shows an estimate as one: shares of the files, no sizes, no verdict, and the command that counts", async () => {
  const uncounted = { file_count: null, size_bytes: null, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0 };
  const estimate = summary({
    algorithm_version: "sample-estimate-1", abstained: null, covered: uncounted, outside: uncounted, descriptors: uncounted,
    estimate: { eligible_file_count: 320, largest_file_count: 32, uniform_sample_size: 224, covered_file_share: 0.9375 },
    rows: [{ pattern: "2026/run-{1}.safetensors", group: 1, matched: uncounted, estimated_file_share: 0.9375, fields: [], examples: ["2026/run-001.safetensors"] }],
  });
  renderInside({ [patternsURL]: estimate });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText("1 pattern holds about 94%")).closest("p")?.textContent).toBe("1 pattern holds about 94% of the 322 files · estimated from 256 sampled names");
  expect(inside.getAllByRole("columnheader").map((cell) => cell.textContent)).toEqual(["Files", "Pattern"]);
  expect(inside.getAllByRole("row")[1].textContent).toBe("~94%2026/run-{1}.safetensors");
  expect(inside.getByText(/whether these patterns sum this folder up is not decided/).textContent).toContain(`varve inventory analyze ${archive.slug} --pattern-counts fresh`);
  expect(inside.queryByText(/GiB/)).toBeNull();
  cleanup();

  // A read-only server counts nothing: it offers no count.
  renderInside({ [patternsURL]: estimate }, { readOnly: true });
  const readOnly = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect((await readOnly.findByText(/whether these patterns sum this folder up is not decided/)).textContent).toBe("No file was counted and no share of the bytes is estimated, so whether these patterns sum this folder up is not decided.");
});

it("shows a counted summary the record stored for a path over a million files, under the summary command", async () => {
  const big = { ...atlasUsage, subtree: { ...atlasUsage.subtree, file_count: 1_500_000 } };
  renderInside({ [usageURL]: big, [patternsURL]: { ...patternsAnswer, subtree: big.subtree } }, { selfRegistered: true, stored: true });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect(await inside.findByText(/1 pattern repeats here/)).toBeTruthy();
  expect(inside.getByText("varve summary archive:atlas/")).toBeTruthy();
  expect(inside.queryByText(/more than the 1,000,000/)).toBeNull();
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
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  // A count of a truncated inventory registers no folder by its objects: registering it is the way then.
  expect((await inside.findByText(/too many to describe on the spot/)).textContent).toBe(`This folder holds 2,345,678 objects, too many to describe on the spot. Running varve inventory analyze ${archive.slug} keeps its patterns ready. If they are still not stored, register it with varve register archive:atlas/ and analyze again.`);
  expect(inside.getByRole("button", { name: "Read anyway (up to 30 seconds)" })).toBeTruthy();
  expect(inside.getByText("varve summary archive:atlas/")).toBeTruthy();
  expect(inside.queryByRole("status")).toBeNull();
  expect(asked(patternsURL)).toBe(1);
  cleanup();

  renderInside({ [patternsURL]: largeFolder("not_analyzed", 2345678) }, { selfRegistered: true, stored: true });
  const registered = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect((await registered.findByText(/too many to describe on the spot/)).textContent).toBe(`This folder holds 2,345,678 objects, too many to describe on the spot. Running varve inventory analyze ${archive.slug} keeps its patterns ready.`);
  cleanup();

  // A read-only server counts nothing: it offers no count.
  renderInside({ [patternsURL]: largeFolder("not_registered", 2345678) }, { readOnly: true });
  const readOnly = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect((await readOnly.findByText(/too many to describe on the spot/)).textContent).toBe("This folder holds 2,345,678 objects, too many to describe on the spot.");
  cleanup();

  // Under a listing of one prefix no inventory analysis stores patterns: nothing keeps them ready.
  renderInside({ [patternsURL]: largeFolder("prefix_listing", 2345678) });
  const prefix = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect((await prefix.findByText(/too many to describe on the spot/)).textContent).toBe("This folder holds 2,345,678 objects, too many to describe on the spot.");
});

it("reads a large folder once Read anyway is pressed, and shows its patterns under the command that prints them", async () => {
  const { asked } = renderInside({ [patternsURL]: readLarge(largeFolder("not_registered", 2345678), patternsAnswer) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect(inside.getByRole("status", { name: "Reading what is inside" }).textContent).toContain("for up to 30 seconds");
  expect((await inside.findByText(/1 pattern holds 300 files/)).closest("p")?.textContent).toBe("1 pattern holds 300 files (93%) · 7.7 GiB (>99%) · from 320 sampled names");
  expect(inside.getByRole("button", { name: "Copy command: varve summary archive:atlas/ --read-large" })).toBeTruthy();
  expect(inside.queryByText(/lower bound/)).toBeNull();
  expect(asked(patternsURL)).toBe(2);
});

it("says a read that stopped early is of the first objects by name, and shows what it found", async () => {
  const stopped = { ...patternsAnswer, coverage: "truncated" as const, read_stopped: { limit_seconds: 30, file_count: 2345678 } };
  const whole = { ...atlasUsage, subtree: measure(2345678, 10000000000), unregistered: measure(2345368, 1753662792) };
  renderInside({ [patternsURL]: readLarge(largeFolder("not_registered", 2345678), stopped), [usageURL]: whole }, { stored: true });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect((await inside.findByText(/^Stopped reading early/)).textContent).toBe("Stopped reading early to answer within 30 seconds: what follows is of the first 322 of 2,345,678 objects by name, so every count and size is a lower bound.");
  expect(inside.getByText(/1 pattern holds 300 files/)).toBeTruthy();
  expect(inside.queryByText(/The inventory is incomplete/)).toBeNull();
  expect(inside.queryByText(/^In registered paths below/)).toBeNull();
});

it("says a read that ran out of its time found no pattern, with what it read", async () => {
  const timeLimit = new Failure(422, "PATH_PATTERNS_TIME_LIMIT", "took too long", { limit_seconds: 30, entries_read: 21000000 });
  renderInside({ [patternsURL]: readLarge(largeFolder("not_registered", 2345678), timeLimit) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect((await inside.findByText(/^Gave up reading/)).textContent).toBe(`Gave up reading after 30 seconds, having read 21,000,000 objects, before any pattern was found. Running varve inventory analyze ${archive.slug} keeps its patterns ready. If they are still not stored, register it with varve register archive:atlas/ and analyze again. Its folders are listed below.`);
  expect(inside.queryByRole("button", { name: "Read anyway (up to 30 seconds)" })).toBeNull();
});

it("says the same of a Bucket's root, under the summary command, with Read anyway", async () => {
  const root = { ...atlasUsage, path: "", subtree: measure(5003071, 63000000000000) };
  renderInside({ [usageURL]: root, [patternsURL]: largeFolder("not_analyzed", 5003071) }, { path: "" });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/too many to describe on the spot/)).textContent).toBe(`This Bucket holds 5,003,071 objects, too many to describe on the spot. Running varve inventory analyze ${archive.slug} keeps its patterns ready.`);
  expect(inside.getByRole("button", { name: "Read anyway (up to 30 seconds)" })).toBeTruthy();
  expect(inside.getByRole("button", { name: "Copy command: varve summary archive:" })).toBeTruthy();
});

it("dates a read asked for with Read anyway by its inventory, though the folder has no stored totals", async () => {
  const withoutStoredTotals = new Failure(422, "USAGE_READ_LIMIT", "no stored totals", { reason: "not_registered", file_count: 2345678, file_count_exact: true, limit_files: 1000000 });
  renderInside({ [usageURL]: withoutStoredTotals, [patternsURL]: readLarge(largeFolder("not_registered", 2345678), patternsAnswer) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect(await inside.findByText(/1 pattern holds 300 files/)).toBeTruthy();
  expect(inside.getByText(/^inventory of/)).toBeTruthy();
});

it("says a stopped read is of the first objects where their count is not known and no pattern sums them up", async () => {
  const stopped = { ...folders, coverage: "truncated" as const, read_stopped: { limit_seconds: 30, file_count: null } };
  renderInside({ [patternsURL]: readLarge(largeFolder("not_registered", 2345678), stopped) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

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
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  fireEvent.click(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  expect(await inside.findByText(/1 pattern holds 300 files/)).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Another inventory" }));
  expect(await inside.findByRole("button", { name: "Read anyway (up to 30 seconds)" })).toBeTruthy();
  expect(asked.filter((value) => value === "true")).toHaveLength(1);
});
