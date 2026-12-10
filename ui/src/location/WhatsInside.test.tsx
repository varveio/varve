import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { components } from "../api/v1.gen";
import { machineKeys } from "../api/v1/machines";
import { archive, archiveRoot, fakeAPI, Failure, page, record } from "../test/v1";
import { atlasUsage, measure, usageChild } from "../test/v1-usage";
import { isBigOverview, pageQuery } from "../overview/analysis";
import { filePatternsQuery, ownSplit, WhatsInside } from "./WhatsInside";

type Summary = components["schemas"]["FilePatternSummary"];

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const patternsURL = `/api/v1/storage/${archive.id}/file-patterns`;
const usageURL = `/api/v1/storage/${archive.id}/usage`;
const pathsURL = `/api/v1/storage/${archive.id}/paths`;

function summary(extra: Partial<Summary>): Summary {
  return {
    storage_id: archive.id, inventory_id: atlasUsage.inventory_id, path: "atlas/", observed_at: atlasUsage.observed_at,
    algorithm_version: "sample-frozen-8", candidate_count: 0, coverage: "full", abstained: false, caps: [], sampled_file_count: 320,
    subtree: atlasUsage.subtree, direct: measure(2, 1024), covered: measure(0, 0), outside: atlasUsage.subtree, outside_unnamed_count: 0,
    outside_examples: [], descriptors: measure(0, 0), descriptor_files: [], immediate_folders: [], uncovered_branches: [], largest_files: [], rows: [],
    ...extra,
  };
}

const counter = { placeholder: 1, name: null, type: "counter" as const, min: "001", max: "300", values: null, same_as_field: null, distinct: null, distinct_more_than: 256, range_status: "complete" as const, fixed_width: 3, calendar_timestamp: false, top_values: [{ value: "001", file_count: 1 }] };

const layouts = summary({
  covered: measure(300, 8245800000), outside: measure(22, 4200000),
  rows: [{ template: "2026/run-{1}.safetensors", group: 1, matched: measure(300, 8245800000), fields: [counter], examples: ["2026/run-001.safetensors"] }],
  uncovered_branches: [{ name: "drafts", subtree: measure(10, 3661768), covered: measure(0, 0), unexplained_bytes: 3661768 }],
});

const folders = summary({
  abstained: true,
  immediate_folders: [{ name: "2026", subtree: measure(310, 8246337208), layout_confirmed: true }, { name: "drafts", subtree: measure(10, 3661768), layout_confirmed: false }],
  largest_files: [{ path: "2026/big.bin", size_bytes: 900000000, allocated_bytes: null }],
});

/** registeredBelow is the registered layer under atlas/: its 2026/ folder, with a description. The list under the card reads it; the card does not. */
const registeredBelow = page([{ ...archiveRoot, path: "atlas/2026/", description: "Atlas results kept for the 2026 paper" }]);

/** Card reads what the page reads for the card: the usage and, where the server looks for layouts, the summary. */
function Card({ offered, path = "atlas/", selfRegistered }: { offered: boolean; path?: string; selfRegistered: boolean }) {
  const usage = useQuery(pageQuery(archive.id, path));
  const patterns = useQuery({ ...filePatternsQuery(archive.id, path, atlasUsage.inventory_id), enabled: offered && !isBigOverview(usage.data) });
  return <WhatsInside kind="bucket" offered={offered} patterns={patterns} relativePath={path} resource={{ id: archive.id, slug: archive.slug }} selfRegistered={selfRegistered} usage={usage} />;
}

function renderInside(answers: Record<string, unknown>, { features = ["file-patterns"], path, selfRegistered = false }: { features?: string[]; path?: string; selfRegistered?: boolean } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const api = fakeAPI({ [usageURL]: atlasUsage, [pathsURL]: registeredBelow, ...answers });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features } });
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}>
    <Card offered={features.includes("file-patterns")} path={path} selfRegistered={selfRegistered} />
  </QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  return { asked: (url: string) => api.fetcher.mock.calls.filter(([request]) => String(request).startsWith(url)).length };
}

it("shows the layouts as the command prints them, under the command, and opens a layout on its values and examples", async () => {
  renderInside({ [patternsURL]: layouts });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect(inside.getByRole("status", { name: "Reading what is inside" })).toBeTruthy();
  expect((await inside.findByText(/1 layout holds 300 files/)).closest("p")?.textContent).toBe("1 layout holds 300 files (93%) · 7.7 GiB (>99%) · from 320 sampled names");
  expect(inside.getByText("varve summary archive:atlas/")).toBeTruthy();
  expect(inside.getByRole("button", { name: /^Copy command: varve summary/ })).toBeTruthy();
  expect(inside.getAllByRole("columnheader").map((cell) => cell.textContent)).toEqual(["Files", "Size", "Layout"]);
  expect(inside.getAllByRole("row")[1].textContent).toBe("3007.7 GiB2026/run-{001..300}.safetensors");
  expect(inside.getByText("{001..300}").className).toContain("inside-brace");
  // Collapsed, the card ends at its layouts: what is outside them is behind the button.
  expect(inside.queryByText(/^Outside the layout/)).toBeNull();
  fireEvent.click(inside.getByRole("button", { name: "Show more", expanded: false }));
  // What is outside names the folder that holds the most of it, a link into that folder.
  expect(inside.getByText(/^Outside the layout/).textContent).toBe("Outside the layout: 22 files · 4.0 MiB · largest share in drafts/ (3.5 MiB)");
  expect(inside.getByRole("link", { name: "drafts/" }).getAttribute("href")).toMatch(/^\/s\/archive\/atlas\/drafts\/?$/);
  // The example is a file of the first layout and is said to be, before what is outside every layout.
  const example = inside.getByText(/^The first layout holds, for example,/);
  expect(example.textContent).toBe("The first layout holds, for example, 2026/run-001.safetensors");
  expect(example.compareDocumentPosition(inside.getByText(/^Outside the layout/)) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

  fireEvent.click(inside.getByRole("button", { name: "2026/run-{001..300}.safetensors", expanded: false }));
  expect(within(inside.getByRole("list", { name: "Example files" })).getByText("2026/run-001.safetensors")).toBeTruthy();
  expect(inside.getByText(/more than 256 values, every one of 001..300/)).toBeTruthy();
});

it("says that no layout repeats and leaves the folders and the files directly here to the list below it, keeping the largest files", async () => {
  const { asked } = renderInside({ [patternsURL]: folders });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText("No layout repeats here.")).closest("p")?.textContent).toBe("No layout repeats here. Its folders and files are listed below.");
  // The list under the card shows the folders and the files directly here, a registered one's description among them.
  expect(inside.queryByRole("table")).toBeNull();
  expect(inside.queryByRole("link")).toBeNull();
  expect(inside.queryByText(/directly in this folder/)).toBeNull();
  expect(inside.queryByText("Atlas results kept for the 2026 paper")).toBeNull();
  expect(asked(pathsURL)).toBe(0);
  expect(inside.getByText(/^Largest files/).textContent).toBe("Largest files: 2026/big.bin (858.3 MiB)");
  // atlas/ is not registered: the usage read says what no registered path below it holds.
  expect(inside.getByText(/^In registered paths below/).textContent).toBe("In registered paths below: 310 files · 7.7 GiB — in none of them: 12 files · 3.5 MiB");
});

it("says how far the layouts found go where they do not sum the path up, and that every file is directly in it where none is in a folder", async () => {
  const row = { template: "2026/run-{1}.safetensors", group: 1, matched: measure(40, 1000000), fields: [counter], examples: ["2026/run-001.safetensors"] };
  renderInside({ [patternsURL]: { ...folders, candidate_count: 1, covered: measure(40, 1000000), rows: [row] } });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/^1 layout repeats here/)).closest("p")?.textContent).toMatch(/^1 layout repeats here, holding \S+ of the files and \S+ of the bytes: too little to sum this folder up\. Its folders and files are listed below\.$/);
  cleanup();

  // A layout of a few large files holds nearly all the bytes and too few of the files: the reason says which.
  renderInside({ [patternsURL]: { ...folders, candidate_count: 1, covered: measure(40, 8_000_000_000), outside_unnamed_count: 1, rows: [{ ...row, matched: measure(40, 8_000_000_000) }] } });
  const heavy = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect((await heavy.findByText(/^1 layout repeats here/)).closest("p")?.textContent).toMatch(/^1 layout repeats here, holding 12% of the files and 9\d% of the bytes: too few of the files to sum this folder up\. Its folders and files are listed below\. 1 of its files is an empty, invalid or folder-marker name\.$/);
  cleanup();

  renderInside({ [patternsURL]: summary({ abstained: true, direct: atlasUsage.subtree }) });
  const direct = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect((await direct.findByText("No layout repeats here.")).closest("p")?.textContent).toBe("No layout repeats here. Its files are listed below.");
  expect(direct.getByText(/directly in this folder/).textContent).toBe("All 322 files are directly in this folder, in no folder under it.");
});

it("says how much is in files directly in the folder where they hold more than half of it", async () => {
  // On a Bucket the files directly in the path are those in no folder listed: here all but one small folder.
  renderInside({ [patternsURL]: { ...folders, immediate_folders: [{ name: "drafts", subtree: measure(10, 3661768), layout_confirmed: false }] } });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText("No layout repeats here.")).closest("p")?.textContent).toBe("No layout repeats here. 7.7 GiB of its 7.7 GiB is in files directly in this folder.");
});

it("keeps the three largest layouts when collapsed, in the order the command prints, and folds everything back with one control", async () => {
  const row = (name: string, files: number, bytes: number, group: number) => ({ template: `${name}/f-{1}.${name}`, group, matched: measure(files, bytes), fields: [counter], examples: [`${name}/f-001.${name}`] });
  // As the answer orders them, by files; the bytes are in the fourth.
  const rows = [row("log", 100, 1_000_000, 1), row("idx", 80, 1_000_000, 2), row("tmp", 60, 1_000_000, 3), row("bam", 40, 8_000_000_000, 4), row("vcf", 30, 200_000_000, 5), row("txt", 1, 100, 6)];
  renderInside({ [patternsURL]: { ...layouts, covered: measure(311, 8_203_000_100), outside: measure(11, 4_200_000), rows } });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  const templates = () => inside.getAllByRole("row").slice(1).map((line) => line.textContent!.replace(/^.*?(?=[a-z]+\/f-)/, ""));

  const more = await inside.findByRole("button", { name: "Show 2 more layouts", expanded: false });
  // The two that hold the bytes and the largest of the rest, where the command prints them.
  expect(templates()).toEqual(["log/f-{001..300}.log", "bam/f-{001..300}.bam", "vcf/f-{001..300}.vcf"]);
  expect(inside.getByText(/the 3 largest shown/)).toBeTruthy();

  fireEvent.click(more);
  expect(templates()).toEqual(["log/f-{001..300}.log", "idx/f-{001..300}.idx", "tmp/f-{001..300}.tmp", "bam/f-{001..300}.bam", "vcf/f-{001..300}.vcf"]);
  expect(inside.queryByText(/the 3 largest shown/)).toBeNull();
  fireEvent.click(inside.getByRole("button", { name: "show them", expanded: false }));
  expect(templates()).toHaveLength(6);
  // The one control is still there with the smaller layouts open, and folds them back too.
  fireEvent.click(inside.getByRole("button", { name: "Show less", expanded: true }));
  expect(templates()).toHaveLength(3);
  expect(inside.queryByRole("button", { name: "hide them" })).toBeNull();
  fireEvent.click(inside.getByRole("button", { name: "Show 2 more layouts" }));
  expect(templates()).toHaveLength(5);
  expect(inside.getByRole("button", { name: "show them", expanded: false })).toBeTruthy();
});

it("says that some layouts would read the same only as a footnote of the smaller layouts, once they are shown", async () => {
  const small = { template: "notes/n-{1}.txt", group: 2, matched: measure(1, 100), fields: [counter], examples: ["notes/n-001.txt"] };
  renderInside({ [patternsURL]: { ...layouts, caps: ["ambiguous_title"], rows: [...layouts.rows, small] } });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  const sentence = "Some layouts would read the same. At most one of those layouts was considered for display.";

  // As the command says it with --all alone: nothing of it stands on the card as it opens.
  fireEvent.click(await inside.findByRole("button", { name: /^Show .*more/, expanded: false }));
  const show = await inside.findByRole("button", { name: "show them", expanded: false });
  expect(inside.queryByText(sentence)).toBeNull();
  fireEvent.click(show);
  expect(inside.getByText(sentence).className).toBe("inside-footnote");
  fireEvent.click(inside.getByRole("button", { name: "hide them" }));
  expect(inside.queryByText(sentence)).toBeNull();
});

it("shows no layouts of a path with more files than a summary reads, and leaves its folders to the list, under varve du", async () => {
  const many = measure(5003071, 63000000000000);
  const answer = { ...atlasUsage, subtree: many, children: [usageChild("atlas/work/", "prefix", measure(5000000, 62000000000000)), usageChild("atlas/small/", "prefix", measure(3000, 1000))] };
  renderInside({ [usageURL]: answer, [patternsURL]: layouts });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/more than the 1,000,000 a summary reads/)).closest("p")?.textContent).toBe("5,003,071 files here, more than the 1,000,000 a summary reads, so no layouts are looked for. Open a folder to see its layouts. Its folders are listed below.");
  expect(inside.getByText("varve du archive:atlas/")).toBeTruthy();
  expect(inside.queryByRole("table")).toBeNull();
});

it("says so where reading the path took too long, and leaves the folders to the list", async () => {
  renderInside({ [patternsURL]: new Failure(422, "FILE_PATTERNS_TIME_LIMIT", "took too long", { limit_seconds: 30, entries_read: 400000 }) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/^Reading this folder took longer/)).textContent).toBe("Reading this folder took longer than 30 seconds, so no layouts are shown. Its folders are listed below.");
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

it("says so where the server looks for no layouts, and leaves the folders to the list", async () => {
  const { asked } = renderInside({ [patternsURL]: layouts }, { features: [] });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect((await inside.findByText(/^This server does not look for layouts\./)).textContent).toBe("This server does not look for layouts. Its folders are listed below.");
  expect(inside.queryByRole("table")).toBeNull();
  expect(asked(patternsURL)).toBe(0);
});

it("is always open: it has no toggle, and reads its answer as it is shown", async () => {
  const { asked } = renderInside({ [patternsURL]: folders });

  expect(await screen.findByText("No layout repeats here.")).toBeTruthy();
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

it("shows a summary that answered though the usage read failed, and waits for one of the inventory the usage counts", async () => {
  renderInside({ [usageURL]: new Failure(500, "INTERNAL", "the usage read failed"), [patternsURL]: layouts });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect(await inside.findByText(/1 layout holds 300 files/)).toBeTruthy();
  expect(inside.queryByText(/the usage read failed/)).toBeNull();
  cleanup();

  // A summary read through another inventory is not shown beside this one's figures.
  renderInside({ [patternsURL]: { ...layouts, inventory_id: "inv_00000000000000000000" } });
  const other = within(await screen.findByRole("region", { name: "What’s inside" }));
  await other.findByText("varve summary archive:atlas/");
  expect(other.queryByText(/1 layout holds/)).toBeNull();
  expect(other.getByRole("status", { name: "Reading what is inside" })).toBeTruthy();
});

it("says a summary read too many entries in the limit's own figure, and offers Try again for a failure", async () => {
  renderInside({ [patternsURL]: new Failure(422, "FILE_PATTERNS_ROW_LIMIT", "too many entries", { limit_rows: 1000000, entries_read: 1000000 }) });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));
  // The folder counts 322 files: the limit is on entries read, and the sentence claims nothing of the files.
  expect((await inside.findByText(/entries a summary reads/)).closest("p")?.textContent).toBe("This folder holds more than the 1,000,000 entries a summary reads, so no layouts are looked for. Open a folder to see its layouts. Its folders are listed below.");
  expect(inside.getByText("varve du archive:atlas/")).toBeTruthy();
  cleanup();

  renderInside({ [patternsURL]: new Failure(500, "INTERNAL", "the summary failed") });
  const failed = within(await screen.findByRole("region", { name: "What’s inside" }));
  expect(await failed.findByText("the summary failed")).toBeTruthy();
  expect(failed.getByRole("button", { name: "Try again" })).toBeTruthy();
});

it("says nothing at a storage's root with more files than a summary reads: the command over the list is the whole card", async () => {
  const many = { ...atlasUsage, path: "", subtree: measure(5003071, 63000000000000) };
  renderInside({ [usageURL]: many, [patternsURL]: layouts }, { path: "" });
  const inside = within(await screen.findByRole("region", { name: "What’s inside" }));

  expect(await inside.findByText("varve du archive:")).toBeTruthy();
  expect(inside.queryByText(/a summary reads/)).toBeNull();
  expect(inside.queryByText(/listed below/)).toBeNull();
});
