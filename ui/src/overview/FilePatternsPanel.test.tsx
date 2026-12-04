import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { components } from "../api/v1.gen";
import { machineKeys } from "../api/v1/machines";
import type { RecordSearch } from "../navigation";
import { archive, fakeAPI, record } from "../test/v1";
import { atlasUsage } from "../test/v1-usage";
import { pageQuery } from "./analysis";
import { FilePatternsPanel } from "./FilePatternsPanel";

type FilePatternSummary = components["schemas"]["FilePatternSummary"];
type Row = components["schemas"]["FilePatternSummaryRow"];

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const url = `/api/v1/storage/${archive.id}/file-patterns`;

function measure<T extends number | null>(file_count: number, size_bytes: T) {
  return { file_count, size_bytes, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0 };
}

function counter(placeholder: number, min: string, max: string, distinct: number, range_status: "complete" | "incomplete") {
  return {
    placeholder, name: null, type: "counter" as const, min, max, values: null, same_as_field: null,
    distinct, distinct_more_than: null, range_status, fixed_width: min.length, calendar_timestamp: false,
    top_values: [{ value: min, file_count: 2 }, { value: max, file_count: 1 }],
  };
}

function row(template: string, group: number, files: number, bytes: number, fields: Row["fields"] = []) {
  return { template, group, matched: measure(files, bytes), fields, examples: [template.replace(/\{\d+\}/g, "01")] };
}

function report(rows: ReturnType<typeof row>[], extra: Partial<FilePatternSummary> = {}): FilePatternSummary {
  const covered = rows.reduce((sum, r) => ({ files: sum.files + r.matched.file_count, bytes: sum.bytes + r.matched.size_bytes }), { files: 0, bytes: 0 });
  return {
    storage_id: archive.id, inventory_id: "inv_d6jd41gfctc5g3p2m7j0", path: "runs/", observed_at: "2026-11-24T03:10:00Z",
    algorithm_version: "sample-frozen-8", candidate_count: rows.length, coverage: "full", abstained: false, caps: [],
    sampled_file_count: covered.files + 2, subtree: measure(covered.files + 2, covered.bytes + 300), direct: measure(2, 300),
    covered: measure(covered.files, covered.bytes), outside: measure(2, 300), outside_unnamed_count: 0,
    outside_examples: [{ path: "README.md", size_bytes: 200, allocated_bytes: null }],
    descriptors: measure(1, 200), descriptor_files: [], immediate_folders: [], uncovered_branches: [], largest_files: [],
    rows, ...extra,
  };
}

/** onDisk is `answer` with each figure's space on disk set to `allocated` of it, its length unless given, as a Filesystem's answer gives it. */
function onDisk(answer: FilePatternSummary, allocated = (m: FilePatternSummary["subtree"]) => m.size_bytes): FilePatternSummary {
  const sized = (m: FilePatternSummary["subtree"]) => ({ ...m, allocated_bytes: allocated(m) });
  return { ...answer, subtree: sized(answer.subtree), covered: sized(answer.covered), outside: sized(answer.outside), rows: answer.rows.map((r) => ({ ...r, matched: sized(r.matched) })) };
}

function renderPanel(answer: FilePatternSummary, overview: boolean, features = ["file-patterns"], kind: "bucket" | "filesystem" = "bucket", search: RecordSearch = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const usage = { ...atlasUsage, path: "runs/", subtree: answer.subtree };
  const { fetcher } = fakeAPI({ [url]: answer, [`/api/v1/storage/${archive.id}/usage`]: usage });
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features } });
  const wrap = (children: ReactNode) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  const Panel = () => {
    const plain = useQuery({ ...pageQuery(archive.id, "runs/"), enabled: overview });
    return <FilePatternsPanel plain={plain.isFetchedAfterMount ? plain.data : undefined} kind={kind} overview={overview} relativePath="runs/" resource={{ id: archive.id, slug: archive.slug }} search={search} />;
  };
  const root = createRootRoute({ component: () => wrap(<Panel />) });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<RouterProvider router={router} />);
  return { get calls() { return fetcher.mock.calls.filter(([request]) => String(request).startsWith(url)); } };
}

it("shows nothing and reads nothing when the record does not advertise file-patterns", async () => {
  const fetcher = renderPanel(report([]), true, []);
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(screen.queryByRole("region", { name: "File patterns" })).toBeNull();
  expect(fetcher.calls).toHaveLength(0);
});

it("shows nothing and reads nothing on an Overview address with filters the Overview refuses", async () => {
  const fetcher = renderPanel(report([]), true, ["file-patterns"], "bucket", { "o.t.stage": "active", view: "overview" });
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(screen.queryByRole("region", { name: "File patterns" })).toBeNull();
  expect(fetcher.calls).toHaveLength(0);
});

it("is closed behind its disclosure on Browse and reads the layouts only once opened", async () => {
  const fetcher = renderPanel(report([row("run-{1}.json", 1, 3, 72, [counter(1, "01", "03", 3, "complete")])]), false);
  const toggle = await screen.findByRole("button", { name: "File patterns" });
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  expect(fetcher.calls).toHaveLength(0);

  fireEvent.click(toggle);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(await screen.findByRole("list", { name: "Layouts" })).toBeTruthy();
  expect(fetcher.calls.map(([request]) => String(request))).toEqual([`${url}?path=runs%2F`]);
});

it("is open on Overview with one line a layout, and opens a line on its sample objects and Fields table", async () => {
  const fetcher = renderPanel(report([row("run-{1}.json", 1, 3, 72, [counter(1, "01", "03", 3, "complete")])], { coverage: "truncated" }), true);
  const toggle = await screen.findByRole("button", { name: "File patterns" });
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(fetcher.calls).toHaveLength(1);

  const panel = screen.getByRole("region", { name: "File patterns" });
  await within(panel).findByText("1 layout holds 60% of the objects and 19% of the bytes here.");
  expect(within(panel).getByText(/inventory is incomplete/).textContent).toBe("The inventory is incomplete, so known sizes and counts are lower bounds and shares are of the objects and bytes it lists.");
  const layout = within(within(panel).getByRole("list", { name: "Layouts" })).getByRole("listitem");
  const details = layout.querySelector("details")!;
  expect(details.open).toBe(false);
  expect(layout.querySelector(".summary-template")?.textContent).toBe("run-{1}.json");
  expect(layout.querySelector(".summary-field")?.getAttribute("title")).toBe("Field 1: counter");
  expect(layout.querySelector(".summary-layout-value")?.textContent).toBe("3 objects · 72 B");
  expect(panel.querySelector(".overview-track")).toBeNull();
  expect(panel.textContent).toContain("2 objects outside these layouts, 300 B, such as README.md.");

  fireEvent.click(layout.querySelector("summary")!);
  expect(details.open).toBe(true);
  expect(within(await within(layout).findByRole("list", { name: "Sample objects" })).getByText("run-01.json")).toBeTruthy();
  const table = within(layout).getByRole("table", { name: "Fields" });
  expect(within(table).getAllByRole("columnheader").map((cell) => cell.textContent)).toEqual(["#", "Name", "Type", "Distinct", "Range", "Top values"]);
  expect(within(table).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell").map((cell) => cell.textContent)))
    .toEqual([["{1}", "—", "counter", "3", "01 – 03", "—"]]);
  const range = within(table).getByRole("cell", { name: "01 – 03" });
  expect(range.getAttribute("title")).toBe("Every value in this range is present.");
  expect(panel.textContent).not.toMatch(/Unavailable|Unknown/);
});

it("shows one line a template in the answer's order, two templates of one group as two lines", async () => {
  renderPanel(report([
    row("run-{1}/part-{2}.parquet", 1, 6, 5400, [counter(1, "01", "06", 6, "complete"), counter(2, "1", "3", 3, "complete")]),
    row("other/x.txt", 2, 4, 40),
    row("run-{1}/log-{2}.txt", 1, 6, 540, [counter(1, "01", "06", 6, "complete"), counter(2, "1", "3", 3, "complete")]),
  ]), true);

  const layouts = await screen.findByRole("list", { name: "Layouts" });
  const items = within(layouts).getAllByRole("listitem");
  expect(items.map((item) => item.querySelector(".summary-template")?.textContent)).toEqual(["run-{1}/part-{2}.parquet", "other/x.txt", "run-{1}/log-{2}.txt"]);
  expect(items.map((item) => item.querySelector(".summary-layout-value")?.textContent)).toEqual(["6 objects · 5.3 KiB", "4 objects · 40 B", "6 objects · 540 B"]);
  expect(screen.getByText(/layouts hold/).textContent).toBe("3 layouts hold 89% of the objects and 95% of the bytes here.");

  fireEvent.click(items[2].querySelector("summary")!);
  expect(within(await within(items[2]).findByRole("list", { name: "Sample objects" })).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["run-01/log-01.txt"]);
  const table = within(items[2]).getByRole("table", { name: "Fields" });
  expect(within(table).getAllByRole("columnheader").map((cell) => cell.textContent)).toEqual(["#", "Name", "Type", "Distinct", "Range", "Top values"]);
  expect(within(table).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell")[1].textContent)).toEqual(["—", "—"]);
});

it("says once that the figures are lower bounds, and in the abstained case one sentence with no lists", async () => {
  renderPanel(report([row("run-{1}.json", 1, 1, 1)], {
    abstained: true, coverage: "truncated",
    immediate_folders: [
      { name: "sequence_read", subtree: measure(9, 900), layout_confirmed: true },
      { name: "alignment", subtree: measure(2, 20), layout_confirmed: false },
    ],
    largest_files: [{ path: "big.bin", size_bytes: 900, allocated_bytes: null }],
  }), true);

  const panel = await screen.findByRole("region", { name: "File patterns" });
  const sentence = await within(panel).findByText(/No one layout describes this folder/);
  expect(sentence.textContent).toBe("No one layout describes this folder; sequence_read/ has its own.");
  expect(within(sentence).getByRole("link", { name: "sequence_read/" }).getAttribute("href")).toBe("/s/archive/runs/sequence_read/?view=overview");
  expect(within(panel).getAllByText(/inventory is incomplete/)).toHaveLength(1);
  expect(within(panel).queryByRole("list")).toBeNull();
  expect(panel.textContent).not.toContain("big.bin");
});

it("shows the first six layouts, then all of them on request, and the branches no layout describes", async () => {
  const rows = Array.from({ length: 8 }, (_, i) => row(`part-${i}/data.bin`, i + 1, 10 - i, 100));
  renderPanel(report(rows, {
    caps: ["model_limit", "depth_limit"],
    uncovered_branches: [{ name: "raw", subtree: measure(5, 900), covered: measure(0, 0), unexplained_bytes: 900 }],
  }), true);

  const layouts = await screen.findByRole("list", { name: "Layouts" });
  expect(within(layouts).getAllByRole("listitem")).toHaveLength(6);
  fireEvent.click(screen.getByRole("button", { name: "Show all 8 layouts" }));
  expect(within(layouts).getAllByRole("listitem")).toHaveLength(8);
  expect(screen.getByRole("link", { name: "See its patterns" }).getAttribute("href")).toBe("/s/archive/runs/raw/?view=overview");
  expect(screen.getByText("More layouts exist than are shown; their objects count as outside.")).toBeTruthy();
  expect(screen.getByText("Names of more than 32 components take no part in the layouts.")).toBeTruthy();
});

it("fills the Fields table from the answer: names, lower bounds, the first three values and dashes", async () => {
  const field = (placeholder: number, extra: Partial<Row["fields"][number]>): Row["fields"][number] => ({
    placeholder, name: null, type: "categorical", min: null, max: null, values: null, same_as_field: null, distinct: null,
    distinct_more_than: null, range_status: null, fixed_width: null, calendar_timestamp: false, top_values: [], ...extra,
  });
  renderPanel(report([row("day={1}/{2}/{3}/{4}-{5}.chrom{6}.bin", 1, 5, 50, [
    field(1, { name: "day", type: "date_iso", min: "2026-01-01", max: "2026-01-30", distinct_more_than: 256 }),
    field(2, { distinct: 10, min: "amber", max: "tundra", top_values: [{ value: "amber", file_count: 3 }, { value: "basalt", file_count: 2 }, { value: "cedar", file_count: 2 }, { value: "dune", file_count: 1 }] }),
    field(3, { type: "short_code", values: ["HG", "NA"], distinct: 2, top_values: [{ value: "NA", file_count: 3 }, { value: "HG", file_count: 2 }] }),
    field(4, { type: "var", distinct: 3, min: "aaaaaaaaaaaaaaaaaaaaaaaaa1", max: "b", top_values: [{ value: "b", file_count: 1 }, { value: "c", file_count: 1 }] }),
    field(5, { type: "var", distinct: 3, same_as_field: 4 }),
    field(6, { type: "counter", distinct: 3, min: "11", max: "22", top_values: [{ value: "22", file_count: 2 }, { value: "11", file_count: 2 }, { value: "20", file_count: 1 }] }),
  ])]), true);

  const layouts = await screen.findByRole("list", { name: "Layouts" });
  expect([...layouts.querySelectorAll(".summary-field")].map((span) => span.getAttribute("title"))).toEqual([
    "Field 1: date_iso (day)", "Field 2: categorical", "Field 3: short_code", "Field 4: var", "Field 5: var, same as field 4", "Field 6: counter",
  ]);
  fireEvent.click(layouts.querySelector("summary")!);

  const table = await within(layouts).findByRole("table", { name: "Fields" });
  expect(within(table).getAllByRole("columnheader").map((cell) => cell.textContent)).toEqual(["#", "Name", "Type", "Distinct", "Range", "Top values"]);
  expect(within(table).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell").map((cell) => cell.textContent))).toEqual([
    ["{1}", "day", "date_iso", "256+", "2026-01-01 – 2026-01-30", "—"],
    ["{2}", "—", "categorical", "10", "amber – tundra", "amberbasaltcedar+7 more"],
    ["{3}", "—", "short_code", "2", "—", "NAHG"],
    ["{4}", "—", "var", "3", "aaaaaaaaaa…aaaaaaaa1 – b", "—"],
    ["{5}", "—", "var", "3", "—", "same as {4}"],
    ["{6}", "—", "counter", "3", "11 – 22", "221120"],
  ]);
  expect(within(table).getByText("basalt").getAttribute("title")).toBe("2 objects");
});

it("names a field of a type it does not know by the type's own word", async () => {
  const unknown = (placeholder: number, type: string, values: [string, string]) =>
    ({ ...counter(placeholder, ...values, 2, "complete"), type: type as Row["fields"][number]["type"], min: null, max: null, range_status: null });
  renderPanel(report([row("{1}/{2}/reads.bam", 1, 5, 50, [unknown(1, "checksum", ["a1", "b2"]), unknown(2, "constructor", ["c1", "c2"])])]), true);

  const line = await screen.findByText("{1}");
  expect(line.getAttribute("title")).toBe("Field 1: checksum");
  fireEvent.click(line.closest("summary")!);
  const table = await screen.findByRole("table", { name: "Fields" });
  expect(within(table).getAllByRole("row").slice(1).map((r) => {
    const [, , type, , , top] = within(r).getAllByRole("cell");
    return [type.textContent, [...top.querySelectorAll(".summary-value")].map((value) => value.textContent)];
  })).toEqual([["checksum", ["a1", "b2"]], ["constructor", ["c1", "c2"]]]);
  expect(within(table).getByText("a1").getAttribute("title")).toBe("2 objects");
});

it("renders layouts and omits sentences for unknown caps", async () => {
  renderPanel(report([row("reads.bam", 1, 5, 50)], {
    caps: ["constructor", "__proto__", "future_limit", "depth_limit"],
  }), true);

  expect(await screen.findByRole("list", { name: "Layouts" })).toBeTruthy();
  const known = screen.getByText("Names of more than 32 components take no part in the layouts.");
  const paragraphs = within(known.parentElement!).getAllByRole("paragraph");
  expect(paragraphs.map((paragraph) => paragraph.textContent)).toEqual([
    "2 objects outside these layouts, 300 B, such as README.md.",
    "Names of more than 32 components take no part in the layouts.",
  ]);
});

it("shares, sizes and counts outside a Filesystem's layouts by space on disk, not length", async () => {
  // Each file takes 4 KiB on disk whatever its length.
  renderPanel(onDisk(report([row("run-{1}.json", 1, 3, 72)]), (m) => 4096 * (m.file_count ?? 0)), true, ["file-patterns"], "filesystem");

  const panel = await screen.findByRole("region", { name: "File patterns" });
  fireEvent.click(within(panel).getByRole("button", { name: "File patterns", expanded: false }));
  expect((await within(panel).findByText(/layout holds/)).textContent).toBe("1 layout holds 60% of the files and 60% of the bytes here.");
  expect(panel.querySelector(".summary-layout-value")?.textContent).toBe("3 files · 12 KiB");
  expect(within(panel).getByText(/outside these layouts/).textContent).toBe("2 files outside these layouts, 8.0 KiB, such as README.md.");
});

it.each([
  ["bucket", "objects", "object"],
  ["filesystem", "files", "file"],
] as const)("counts a %s's %s in every sentence, figure and hover", async (kind, many, one) => {
  const answer = report([
    row("run-{1}.json", 1, 3, 72, [counter(1, "01", "03", 3, "complete")]),
    row("run-{1}.json.sig", 1, 1, 8),
  ], { coverage: "truncated", caps: ["model_limit"] });
  renderPanel(kind === "filesystem" ? onDisk(answer) : answer, true, ["file-patterns"], kind);

  const panel = await screen.findByRole("region", { name: "File patterns" });
  if (kind === "filesystem") fireEvent.click(within(panel).getByRole("button", { name: "File patterns", expanded: false }));
  expect((await within(panel).findByText(/layouts hold/)).textContent).toBe(`2 layouts hold 67% of the ${many} and 21% of the bytes here.`);
  expect(within(panel).getByText(/inventory is incomplete/).textContent).toBe(`The inventory is incomplete, so known sizes and counts are lower bounds and shares are of the ${many} and bytes it lists.`);
  expect(within(panel).getByText(/open a layout/).textContent).toBe(`Shown relative to this folder; open a layout for example ${many} and what each numbered part holds.`);
  const [summary, sig] = panel.querySelectorAll("summary");
  expect([summary, sig].map((line) => line.getAttribute("title"))).toEqual(["run-{1}.json", "run-{1}.json.sig"]);
  expect(summary.querySelector(".summary-layout-value")?.textContent).toBe(`3 ${many} · 72 B`);
  expect(sig.querySelector(".summary-layout-value")?.textContent).toBe(`1 ${one} · 8 B`);
  expect(within(panel).getByText(/outside these layouts/).textContent).toBe(`2 ${many} outside these layouts, 300 B, such as README.md.`);
  expect(within(panel).getByText(/More layouts exist/).textContent).toBe(`More layouts exist than are shown; their ${many} count as outside.`);

  fireEvent.click(summary);
  expect(await within(panel).findAllByRole("list", { name: `Sample ${many}` })).toHaveLength(1);
  expect(within(panel).getAllByText(`Sample ${many}`)).toHaveLength(1);
});

it.each([
  ["bucket", "objects"],
  ["filesystem", "files"],
] as const)("says a %s's empty folder lists no %s", async (kind, many) => {
  renderPanel(report([], { abstained: true, subtree: measure(0, 0) }), true, ["file-patterns"], kind);
  if (kind === "filesystem") fireEvent.click(await screen.findByRole("button", { name: "File patterns", expanded: false }));
  expect((await screen.findByText(/This inventory lists no/)).textContent).toBe(`This inventory lists no ${many} under this folder.`);
});

it("shows a repeated folder's relative path field: its type, a key's name and the count of paths", async () => {
  const field = (placeholder: number, extra: Partial<Row["fields"][number]>): Row["fields"][number] => ({
    placeholder, name: null, type: "var", min: null, max: null, values: null, same_as_field: null, distinct: null,
    distinct_more_than: null, range_status: null, fixed_width: null, calendar_timestamp: false, top_values: [], ...extra,
  });
  // The two rows of the HTTP answer's fixture (internal/server/summary_folders_test.go):
  // 258 literal paths, past the cap, which has no top values, and two day= folders of 16 paths.
  renderPanel(report([
    row("runs/{1}/qc/{2}", 1, 258, 2580, [
      field(1, { distinct: 2, top_values: [{ value: "run-alpha", file_count: 129 }, { value: "run-beta", file_count: 129 }] }),
      field(2, { type: "relative_path", distinct_more_than: 256 }),
    ]),
    row("days/day={1}/{2}", 2, 32, 320, [
      field(1, { name: "day", distinct: 2, fixed_width: 10, top_values: [{ value: "2026-11-24", file_count: 16 }, { value: "2026-11-25", file_count: 16 }] }),
      field(2, { type: "relative_path", distinct: 16, top_values: [{ value: "aaaa_report.aadw", file_count: 2 }] }),
    ]),
  ]), true);

  const layouts = await screen.findByRole("list", { name: "Layouts" });
  expect([...layouts.querySelectorAll(".summary-field")].map((span) => span.getAttribute("title"))).toEqual([
    "Field 1: var", "Field 2: relative_path", "Field 1: var (day)", "Field 2: relative_path",
  ]);
  const cells = async (item: Element) => {
    fireEvent.click(item.querySelector("summary")!);
    const table = await within(item as HTMLElement).findByRole("table", { name: "Fields" });
    return within(table).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell").slice(0, 4).map((cell) => cell.textContent));
  };
  const [runs, days] = within(layouts).getAllByRole("listitem");
  expect(await cells(runs)).toEqual([
    ["{1}", "—", "var", "2"],
    ["{2}", "—", "relative_path", "256+"],
  ]);
  expect(await cells(days)).toEqual([
    ["{1}", "day", "var", "2"],
    ["{2}", "—", "relative_path", "16"],
  ]);
});
